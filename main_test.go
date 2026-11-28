package main

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"roon-player/roon"
)

func TestRoonProtocolAndWebUI(t *testing.T) {
	upgrader := websocket.Upgrader{}
	controlReceived := make(chan string, 2)
	queuePlayed := make(chan int, 2)

	mockCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api" {
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			msg, err := roon.ParseMooMessage(data)
			if err != nil {
				t.Errorf("ParseMooMessage error: %v", err)
				return
			}

			switch msg.Service + "/" + msg.Name {
			case "com.roonlabs.registry:1/info":
				body := `{"core_id":"core-123","display_name":"Test Roon Core","display_version":"2.0"}`
				pkt := "MOO/1 COMPLETE Success\nRequest-Id: " + msg.RequestID + "\nContent-Type: application/json\nContent-Length: " + itoa(len(body)) + "\n\n" + body
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.registry:1/register":
				body := `{"core_id":"core-123","display_name":"Test Roon Core","display_version":"2.0","token":"tok-v2","provided_services":["com.roonlabs.transport:2","com.roonlabs.image:1","com.roonlabs.browse:1"]}`
				pkt := "MOO/1 CONTINUE Registered\nRequest-Id: " + msg.RequestID + "\nContent-Type: application/json\nContent-Length: " + itoa(len(body)) + "\n\n" + body
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.transport:2/subscribe_zones":
				body := `{"zones":[{"zone_id":"z1","display_name":"Questyle CMA400i","state":"playing","is_play_allowed":true,"is_pause_allowed":true,"is_seek_allowed":true,"now_playing":{"seek_position":42,"length":240,"image_key":"img1","three_line":{"line1":"So What","line2":"Miles Davis","line3":"Kind of Blue"}},"outputs":[{"output_id":"o1","zone_id":"z1","display_name":"Questyle CMA400i","source_controls":[{"control_key":"1","display_name":"xCORE USB Audio 2.0","status":"indeterminate"}],"volume":{"type":"db","min":-80,"max":0,"value":-24.5,"step":0.5,"is_muted":false}}]}]}`
				pkt := "MOO/1 CONTINUE Subscribed\nRequest-Id: " + msg.RequestID + "\nContent-Type: application/json\nContent-Length: " + itoa(len(body)) + "\n\n" + body
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.transport:2/subscribe_queue":
				body := `{"items":[{"queue_item_id":101,"length":240,"image_key":"img1","three_line":{"line1":"So What","line2":"Miles Davis","line3":"Kind of Blue"}},{"queue_item_id":102,"length":315,"image_key":"img2","three_line":{"line1":"Freddie Freeloader","line2":"Miles Davis","line3":"Kind of Blue"}}]}`
				pkt := "MOO/1 CONTINUE Subscribed\nRequest-Id: " + msg.RequestID + "\nContent-Type: application/json\nContent-Length: " + itoa(len(body)) + "\n\n" + body
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.transport:2/play_from_here":
				var payload map[string]any
				_ = msg.UnmarshalBody(&payload)
				if qid, ok := payload["queue_item_id"].(float64); ok {
					queuePlayed <- int(qid)
				}
				pkt := "MOO/1 COMPLETE Success\nRequest-Id: " + msg.RequestID + "\n\n"
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.transport:2/control":
				var payload map[string]any
				_ = msg.UnmarshalBody(&payload)
				if ctrl, ok := payload["control"].(string); ok {
					controlReceived <- ctrl
				}
				pkt := "MOO/1 COMPLETE Success\nRequest-Id: " + msg.RequestID + "\n\n"
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.browse:1/browse":
				body := `{"action":"list","list":{"title":"Search Results","count":2,"level":1}}`
				pkt := "MOO/1 COMPLETE Success\nRequest-Id: " + msg.RequestID + "\nContent-Type: application/json\nContent-Length: " + itoa(len(body)) + "\n\n" + body
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.browse:1/load":
				body := `{"offset":0,"list":{"title":"Albums","count":3,"level":2},"items":[{"title":"Search","item_key":"k-search","input_prompt":{"prompt":"Search","action":"Go"}},{"title":"Kind of Blue","subtitle":"[[487802|Miles Davis]]","item_key":"k-qobuz-alb","hint":"list","image_key":"img-qobuz"},{"title":"Sketches of Spain","subtitle":"Miles Davis","item_key":"k-local-alb","hint":"list","image_key":"img-local"}]}`
				pkt := "MOO/1 COMPLETE Success\nRequest-Id: " + msg.RequestID + "\nContent-Type: application/json\nContent-Length: " + itoa(len(body)) + "\n\n" + body
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))

			case "com.roonlabs.image:1/get_image":
				imgBytes := "FAKE_JPEG_DATA"
				pkt := "MOO/1 COMPLETE Success\nRequest-Id: " + msg.RequestID + "\nContent-Type: image/jpeg\nContent-Length: " + itoa(len(imgBytes)) + "\n\n" + imgBytes
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte(pkt))
			}
		}
	}))
	defer mockCore.Close()

	u, err := url.Parse(mockCore.URL)
	if err != nil {
		t.Fatal(err)
	}

	tmpCfg := filepath.Join(t.TempDir(), "config.json")
	client := roon.NewClient(roon.ExtensionInfo{
		ExtensionID:    "com.test.player",
		DisplayName:    "Test Player",
		DisplayVersion: "1.1.0",
		Publisher:      "Tester",
		Email:          "test@example.com",
	}, tmpCfg, nil)
	defer client.Stop()

	if err := client.ConnectDirect(u.Hostname(), u.Port()); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		paired, _, zones := client.GetStatusSnapshot()
		if paired && len(zones) == 1 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	client.EnsureQueueSubscription("z1")
	for time.Now().Before(deadline) {
		q, _ := client.GetQueue("z1")
		if len(q) == 2 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	funcMap := template.FuncMap{
		"formatTime":       func(sec int) string { return "0:42" },
		"formatVolume":     func(v *roon.OutputVolume) string { return "-24.5 dB" },
		"derefFloat":       func(p *float64, f float64) float64 { return f },
		"roundFloat":       func(p *float64) int { return 240 },
		"add":              func(a, b int) int { return a + b },
		"isCategoryFolder": func(it roon.BrowseItem) bool { return false },
	}
	tmpl, err := template.New("").Funcs(funcMap).ParseFS(embeddedWeb, "web/index.html", "web/player.html", "web/browse.html")
	if err != nil {
		t.Fatalf("ParseFS failed: %v", err)
	}

	app := &App{
		roonClient: client,
		bridge:     NewBridgeManager(),
		tmpl:       tmpl,
		sseClients: make(map[chan sseEvent]struct{}),
		quitCh:     make(chan struct{}),
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	app.handleIndex(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	bodyStr := rec.Body.String()
	for _, want := range []string{
		"Test Roon Core",
		"So What",
		"Freddie Freeloader",
		"Questyle CMA400i",
		"Play Queue",
		"Search Music",
	} {
		if !strings.Contains(bodyStr, want) {
			t.Errorf("expected rendered HTML to contain %q", want)
		}
	}

	// Test Queue PlayFromHere
	qReq := httptest.NewRequest(http.MethodPost, "/api/queue/play", strings.NewReader("zone_id=z1&queue_item_id=102"))
	qReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	qRec := httptest.NewRecorder()
	app.handleQueuePlay(qRec, qReq)
	select {
	case qid := <-queuePlayed:
		if qid != 102 {
			t.Fatalf("expected queue_item_id 102, got %d", qid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for play_from_here")
	}

	// Test Search endpoint & Qobuz album suffixing
	sReq := httptest.NewRequest(http.MethodPost, "/api/browse/search", strings.NewReader("query=Miles"))
	sReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sRec := httptest.NewRecorder()
	app.handleBrowseSearch(sRec, sReq)
	sBody := sRec.Body.String()
	if !strings.Contains(sBody, "Kind of Blue (Qobuz)") {
		t.Fatalf("expected Qobuz album to be suffixed with '(Qobuz)', got: %s", sBody)
	}
	if strings.Contains(sBody, "Sketches of Spain (Qobuz)") || !strings.Contains(sBody, "Sketches of Spain") {
		t.Fatalf("expected local album 'Sketches of Spain' without '(Qobuz)', got: %s", sBody)
	}
	if strings.Contains(sBody, "[[487802|") {
		t.Fatalf("expected Roon link markup to be stripped from subtitle, got: %s", sBody)
	}

	// Test Zone Persistence
	zReq := httptest.NewRequest(http.MethodPost, "/api/select-zone", strings.NewReader("zone_id=z-custom-99"))
	zReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	zRec := httptest.NewRecorder()
	app.handleSelectZone(zRec, zReq)
	if got := client.GetSelectedZoneID(); got != "z-custom-99" {
		t.Fatalf("expected persisted zone 'z-custom-99', got %q", got)
	}
	clientReloaded := roon.NewClient(roon.ExtensionInfo{ExtensionID: "com.test.player"}, tmpCfg, nil)
	if got := clientReloaded.GetSelectedZoneID(); got != "z-custom-99" {
		t.Fatalf("expected reloaded client to have zone 'z-custom-99', got %q", got)
	}

	// Test Compact Stream Quality Formatting
	if got := formatCompactQuality("PCM", 44100, 16); got != "PCM 44/16" {
		t.Fatalf("expected 'PCM 44/16', got %q", got)
	}
	if got := formatCompactQuality("PCM", 96000, 24); got != "PCM 96/24" {
		t.Fatalf("expected 'PCM 96/24', got %q", got)
	}
	if got := formatCompactQuality("DSD", 2822400, 1); got != "DSD64" {
		t.Fatalf("expected 'DSD64', got %q", got)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
