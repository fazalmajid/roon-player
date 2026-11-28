package roon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type MooMessage struct {
	Verb          string
	Service       string
	Name          string
	RequestID     string
	ContentType   string
	ContentLength int
	Headers       map[string]string
	Body          []byte
}

func (m *MooMessage) UnmarshalBody(v any) error {
	if len(m.Body) == 0 {
		return nil
	}
	return json.Unmarshal(m.Body, v)
}

type MooResponseHandler func(msg *MooMessage)

type Moo struct {
	mu        sync.Mutex
	conn      *websocket.Conn
	host      string
	port      string
	reqID     int
	subKey    int
	requests  map[string]MooResponseHandler
	onRequest func(m *Moo, msg *MooMessage)
	onClose   func(m *Moo)
	closeOnce sync.Once
	closed    bool
	stopPing  chan struct{}
}

func DialMoo(host, port string, onRequest func(m *Moo, msg *MooMessage), onClose func(m *Moo)) (*Moo, error) {
	url := fmt.Sprintf("ws://%s:%s/api", host, port)
	dialer := websocket.Dialer{
		HandshakeTimeout: 5 * time.Second,
	}
	conn, _, err := dialer.Dial(url, nil)
	if err != nil {
		return nil, err
	}

	m := &Moo{
		conn:      conn,
		host:      host,
		port:      port,
		requests:  make(map[string]MooResponseHandler),
		onRequest: onRequest,
		onClose:   onClose,
		stopPing:  make(chan struct{}),
	}

	isAlive := true
	var aliveMu sync.Mutex
	conn.SetPongHandler(func(appData string) error {
		aliveMu.Lock()
		isAlive = true
		aliveMu.Unlock()
		return nil
	})

	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-m.stopPing:
				return
			case <-ticker.C:
				aliveMu.Lock()
				alive := isAlive
				isAlive = false
				aliveMu.Unlock()
				if !alive {
					log.Printf("Roon API connection to %s:%s closed due to missed heartbeat", host, port)
					m.Close()
					return
				}
				m.mu.Lock()
				if !m.closed {
					_ = m.conn.WriteControl(websocket.PingMessage, []byte{}, time.Now().Add(5*time.Second))
				}
				m.mu.Unlock()
			}
		}
	}()

	go m.readLoop()

	return m, nil
}

func (m *Moo) readLoop() {
	defer m.Close()
	for {
		_, data, err := m.conn.ReadMessage()
		if err != nil {
			return
		}
		if len(data) == 0 {
			continue
		}
		msg, err := ParseMooMessage(data)
		if err != nil {
			log.Printf("MOO parse error: %v", err)
			return
		}
		if msg.Verb == "REQUEST" {
			if m.onRequest != nil {
				go m.onRequest(m, msg)
			}
		} else {
			m.mu.Lock()
			cb, ok := m.requests[msg.RequestID]
			if ok && msg.Verb == "COMPLETE" {
				delete(m.requests, msg.RequestID)
			}
			m.mu.Unlock()
			if ok && cb != nil {
				cb(msg)
			}
		}
	}
}

func (m *Moo) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		close(m.stopPing)
		_ = m.conn.Close()
		reqs := m.requests
		m.requests = make(map[string]MooResponseHandler)
		m.mu.Unlock()

		for _, cb := range reqs {
			if cb != nil {
				cb(nil)
			}
		}
		if m.onClose != nil {
			m.onClose(m)
		}
	})
}

func (m *Moo) SendRequest(serviceAndName string, body any, cb MooResponseHandler) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fmt.Errorf("moo connection closed")
	}
	reqID := strconv.Itoa(m.reqID)
	m.reqID++
	if cb != nil {
		m.requests[reqID] = cb
	}
	m.mu.Unlock()

	pkt, err := formatMooPacket("REQUEST", serviceAndName, reqID, body)
	if err != nil {
		return err
	}
	return m.writeBinary(pkt)
}

func (m *Moo) Subscribe(serviceName, reqName string, args map[string]any, cb MooResponseHandler) (func(), error) {
	m.mu.Lock()
	subKey := m.subKey
	m.subKey++
	m.mu.Unlock()

	if args == nil {
		args = make(map[string]any)
	}
	args["subscription_key"] = subKey

	err := m.SendRequest(serviceName+"/subscribe_"+reqName, args, cb)
	if err != nil {
		return nil, err
	}

	unsub := func() {
		_ = m.SendRequest(serviceName+"/unsubscribe_"+reqName, map[string]any{
			"subscription_key": subKey,
		}, nil)
	}
	return unsub, nil
}

func (m *Moo) SendContinue(reqID, name string, body any) error {
	pkt, err := formatMooPacket("CONTINUE", name, reqID, body)
	if err != nil {
		return err
	}
	return m.writeBinary(pkt)
}

func (m *Moo) SendComplete(reqID, name string, body any) error {
	pkt, err := formatMooPacket("COMPLETE", name, reqID, body)
	if err != nil {
		return err
	}
	return m.writeBinary(pkt)
}

func (m *Moo) writeBinary(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return fmt.Errorf("connection closed")
	}
	return m.conn.WriteMessage(websocket.BinaryMessage, data)
}

func formatMooPacket(verb, name, reqID string, body any) ([]byte, error) {
	var bodyBytes []byte
	var contentType string

	if body != nil {
		switch b := body.(type) {
		case []byte:
			bodyBytes = b
			contentType = "application/octet-stream"
		default:
			var err error
			bodyBytes, err = json.Marshal(body)
			if err != nil {
				return nil, err
			}
			contentType = "application/json"
		}
	}

	var buf bytes.Buffer
	buf.WriteString(fmt.Sprintf("MOO/1 %s %s\n", verb, name))
	buf.WriteString(fmt.Sprintf("Request-Id: %s\n", reqID))
	if len(bodyBytes) > 0 {
		buf.WriteString(fmt.Sprintf("Content-Length: %d\n", len(bodyBytes)))
		buf.WriteString(fmt.Sprintf("Content-Type: %s\n", contentType))
	}
	buf.WriteByte('\n')
	if len(bodyBytes) > 0 {
		buf.Write(bodyBytes)
	}
	return buf.Bytes(), nil
}

func ParseMooMessage(buf []byte) (*MooMessage, error) {
	if len(buf) == 0 {
		return nil, fmt.Errorf("empty MOO message")
	}

	msg := &MooMessage{
		Headers: make(map[string]string),
	}

	// Find first line
	nl := bytes.IndexByte(buf, '\n')
	if nl < 0 {
		return nil, fmt.Errorf("no newline in MOO message")
	}
	firstLine := strings.TrimSuffix(string(buf[:nl]), "\r")
	if !strings.HasPrefix(firstLine, "MOO/1 ") {
		return nil, fmt.Errorf("invalid MOO prefix: %s", firstLine)
	}
	restFirst := firstLine[6:]
	sp := strings.IndexByte(restFirst, ' ')
	if sp < 0 {
		return nil, fmt.Errorf("invalid MOO first line: %s", firstLine)
	}
	msg.Verb = restFirst[:sp]
	target := restFirst[sp+1:]
	if msg.Verb == "REQUEST" {
		slash := strings.IndexByte(target, '/')
		if slash < 0 {
			return nil, fmt.Errorf("invalid MOO REQUEST target: %s", target)
		}
		msg.Service = target[:slash]
		msg.Name = target[slash+1:]
	} else {
		msg.Name = target
	}

	pos := nl + 1
	hasContentLen := false
	for pos < len(buf) {
		nextNL := bytes.IndexByte(buf[pos:], '\n')
		if nextNL < 0 {
			return nil, fmt.Errorf("missing header end newline")
		}
		line := strings.TrimSuffix(string(buf[pos:pos+nextNL]), "\r")
		pos += nextNL + 1
		if line == "" {
			// End of headers
			if msg.RequestID == "" {
				return nil, fmt.Errorf("missing Request-Id header")
			}
			if hasContentLen && msg.ContentLength > 0 {
				if pos+msg.ContentLength > len(buf) {
					return nil, fmt.Errorf("truncated MOO body: want %d, have %d", msg.ContentLength, len(buf)-pos)
				}
				msg.Body = buf[pos : pos+msg.ContentLength]
			}
			return msg, nil
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			return nil, fmt.Errorf("bad header line: %s", line)
		}
		k := strings.TrimSpace(line[:colon])
		v := strings.TrimSpace(line[colon+1:])
		switch k {
		case "Content-Type":
			msg.ContentType = v
		case "Content-Length":
			cl, err := strconv.Atoi(v)
			if err != nil {
				return nil, fmt.Errorf("invalid Content-Length: %v", err)
			}
			msg.ContentLength = cl
			hasContentLen = true
		case "Request-Id":
			msg.RequestID = v
		default:
			msg.Headers[k] = v
		}
	}

	return nil, fmt.Errorf("unexpected EOF in MOO headers")
}
