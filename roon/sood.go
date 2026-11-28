package roon

import (
	"crypto/rand"
	"fmt"
	"log"
	"net"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	SoodPort        = 9003
	SoodMulticastIP = "239.255.90.90"
	RoonServiceID   = "00720724-5143-4a9b-abac-0e50cba674bb"
)

type SoodMessage struct {
	FromIP   string
	FromPort int
	Type     byte
	Props    map[string]string
}

type Sood struct {
	mu      sync.Mutex
	running bool
	stopCh  chan struct{}
	onMsg   func(*SoodMessage)
	conns   []*net.UDPConn
}

func NewSood(onMsg func(*SoodMessage)) *Sood {
	return &Sood{
		onMsg: onMsg,
	}
}

func (s *Sood) Start() error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = true
	s.stopCh = make(chan struct{})
	s.mu.Unlock()

	s.initSockets()

	// Send initial query immediately and periodically
	go func() {
		s.Query(map[string]string{
			"query_service_id": RoonServiceID,
		})
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-ticker.C:
				s.Query(map[string]string{
					"query_service_id": RoonServiceID,
				})
			}
		}
	}()

	return nil
}

func (s *Sood) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return
	}
	s.running = false
	close(s.stopCh)
	for _, c := range s.conns {
		_ = c.Close()
	}
	s.conns = nil
}

func (s *Sood) initSockets() {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 1. Multicast listener on 239.255.90.90:9003
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			maddr := &net.UDPAddr{IP: net.ParseIP(SoodMulticastIP), Port: SoodPort}
			conn, err := net.ListenMulticastUDP("udp4", &iface, maddr)
			if err == nil {
				s.conns = append(s.conns, conn)
				go s.readLoop(conn)
			}
		}
	}

	// 2. Unicast/Broadcast socket on ephemeral port per interface IPv4
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil {
				continue
			}
			conn, err := listenReuseUDP("udp4", &net.UDPAddr{IP: ipnet.IP, Port: 0})
			if err == nil {
				s.conns = append(s.conns, conn)
				go s.readLoop(conn)
			}
		}
	}
}

func listenReuseUDP(network string, laddr *net.UDPAddr) (*net.UDPConn, error) {
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var operr error
			_ = c.Control(func(fd uintptr) {
				operr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
				_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BROADCAST, 1)
			})
			return operr
		},
	}
	pktConn, err := lc.ListenPacket(nil, network, laddr.String())
	if err != nil {
		return nil, err
	}
	return pktConn.(*net.UDPConn), nil
}

func (s *Sood) readLoop(conn *net.UDPConn) {
	buf := make([]byte, 65535)
	for {
		n, raddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		msg := parseSoodPacket(buf[:n], raddr)
		if msg != nil && s.onMsg != nil {
			s.onMsg(msg)
		}
	}
}

func (s *Sood) Query(props map[string]string) {
	if props == nil {
		props = make(map[string]string)
	}
	if _, ok := props["_tid"]; !ok {
		props["_tid"] = newUUID()
	}

	pkt := encodeSoodPacket('Q', props)

	s.mu.Lock()
	conns := append([]*net.UDPConn(nil), s.conns...)
	s.mu.Unlock()

	mcastAddr := &net.UDPAddr{IP: net.ParseIP(SoodMulticastIP), Port: SoodPort}
	bcastAddr := &net.UDPAddr{IP: net.IPv4bcast, Port: SoodPort}
	localAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: SoodPort}

	for _, conn := range conns {
		_, _ = conn.WriteToUDP(pkt, mcastAddr)
		_, _ = conn.WriteToUDP(pkt, bcastAddr)
		_, _ = conn.WriteToUDP(pkt, localAddr)
	}

	// Also send to subnet broadcast addresses
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, addr := range addrs {
				ipnet, ok := addr.(*net.IPNet)
				if !ok || ipnet.IP.To4() == nil {
					continue
				}
				ip4 := ipnet.IP.To4()
				mask := ipnet.Mask
				if len(mask) == 4 {
					bcast := net.IPv4(
						ip4[0]|(^mask[0]),
						ip4[1]|(^mask[1]),
						ip4[2]|(^mask[2]),
						ip4[3]|(^mask[3]),
					)
					subBcast := &net.UDPAddr{IP: bcast, Port: SoodPort}
					for _, conn := range conns {
						_, _ = conn.WriteToUDP(pkt, subBcast)
					}
				}
			}
		}
	}
}

func encodeSoodPacket(msgType byte, props map[string]string) []byte {
	var buf []byte
	buf = append(buf, 'S', 'O', 'O', 'D', 2, msgType)
	for k, v := range props {
		kb := []byte(k)
		vb := []byte(v)
		buf = append(buf, byte(len(kb)))
		buf = append(buf, kb...)
		vlen := len(vb)
		buf = append(buf, byte(vlen>>8), byte(vlen&0xff))
		buf = append(buf, vb...)
	}
	return buf
}

func parseSoodPacket(buf []byte, raddr *net.UDPAddr) *SoodMessage {
	if len(buf) < 6 {
		return nil
	}
	if string(buf[0:4]) != "SOOD" || buf[4] != 2 {
		return nil
	}
	msg := &SoodMessage{
		FromIP:   raddr.IP.String(),
		FromPort: raddr.Port,
		Type:     buf[5],
		Props:    make(map[string]string),
	}
	pos := 6
	for pos < len(buf) {
		klen := int(buf[pos])
		pos++
		if klen == 0 || pos+klen > len(buf) {
			return nil
		}
		key := string(buf[pos : pos+klen])
		pos += klen
		if pos+2 > len(buf) {
			return nil
		}
		vlen := (int(buf[pos]) << 8) | int(buf[pos+1])
		pos += 2
		var val string
		if vlen == 0xffff {
			val = ""
		} else if vlen > 0 {
			if pos+vlen > len(buf) {
				return nil
			}
			val = string(buf[pos : pos+vlen])
			pos += vlen
		}
		msg.Props[key] = val
	}
	if replyAddr, ok := msg.Props["_replyaddr"]; ok && replyAddr != "" {
		msg.FromIP = replyAddr
		delete(msg.Props, "_replyaddr")
	}
	if _, ok := msg.Props["_replyport"]; ok {
		delete(msg.Props, "_replyport")
	}
	return msg
}

func newUUID() string {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	if err != nil {
		log.Printf("rand error: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
