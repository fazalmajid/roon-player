package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"roon-player/roon"
)

func TestRouteProtection(t *testing.T) {
	newApp := func() (*App, http.Handler) {
		app := &App{
			bridge:     NewBridgeManager(),
			roonClient: roon.NewClient(roon.ExtensionInfo{}, "", nil),
			sseClients: make(map[chan sseEvent]struct{}),
			quitCh:     make(chan struct{}),
		}
		h, err := app.routes()
		if err != nil {
			t.Fatal(err)
		}
		return app, h
	}
	for _, tc := range []struct {
		name, method, host string
		header             map[string]string
		code               int
		quit               bool
	}{
		{"same origin", "POST", "127.0.0.1:1234", map[string]string{"Sec-Fetch-Site": "same-origin"}, 200, true},
		{"non-browser", "POST", "localhost:1234", nil, 200, true},
		{"get", "GET", "127.0.0.1:1234", nil, 405, false},
		{"cross site", "POST", "127.0.0.1:1234", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403, false},
		{"foreign origin", "POST", "127.0.0.1:1234", map[string]string{"Origin": "http://evil.example"}, 403, false},
		{"other local port", "POST", "127.0.0.1:1234", map[string]string{"Origin": "http://127.0.0.1:9"}, 403, false},
		{"rebinding", "POST", "evil.example:1234", map[string]string{"Origin": "http://evil.example:1234"}, 403, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, h := newApp()
			req := httptest.NewRequest(tc.method, "/api/quit", nil)
			req.Host = tc.host
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			quit := false
			select {
			case <-app.quitCh:
				quit = true
			default:
			}
			if rec.Code != tc.code || quit != tc.quit {
				t.Fatalf("code %d quit %v, want %d %v", rec.Code, quit, tc.code, tc.quit)
			}
		})
	}
}

// stubCommands replaces PATH with a directory holding only fake wpctl and sudo,
// so no real command can run. It returns a function reading the call log.
func stubCommands(t *testing.T, wpctlStatus, svstat string) func() string {
	t.Helper()
	dir := t.TempDir()
	logf := filepath.Join(dir, "log")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("wpctl", "if [ \"$1\" = status ]; then echo '"+wpctlStatus+"'; else echo \"wpctl $*\" >> '"+logf+"'; fi\n")
	write("sudo", "echo \"$*\" >> '"+logf+"'\nif [ \"$1\" = svstat ]; then echo '"+svstat+"'; fi\n")
	t.Setenv("PATH", dir)
	return func() string {
		b, _ := os.ReadFile(logf)
		return string(b)
	}
}

func setServiceDir(t *testing.T, dir string) {
	old := roonServiceDir
	roonServiceDir = dir
	t.Cleanup(func() { roonServiceDir = old })
}

const dacLine = " 103. xCORE USB Audio 2.0 [alsa]"

func TestBridgeShutdown(t *testing.T) {
	setServiceDir(t, filepath.Join(t.TempDir(), "none"))

	t.Run("enabled", func(t *testing.T) {
		calls := stubCommands(t, dacLine, "")
		b := NewBridgeManager()
		if err := b.Enable(); err != nil {
			t.Fatal(err)
		}
		if err := b.Shutdown(); err != nil {
			t.Fatal(err)
		}
		want := "wpctl set-profile 103 0\nsystemctl start roonbridge\nsystemctl stop roonbridge\nwpctl set-profile 103 1\n"
		if got := calls(); got != want {
			t.Fatalf("calls:\n%swant:\n%s", got, want)
		}
		if b.Enable() == nil {
			t.Fatal("Enable succeeded after Shutdown")
		}
	})

	t.Run("no DAC", func(t *testing.T) {
		calls := stubCommands(t, "nothing", "")
		b := NewBridgeManager()
		if b.Enable() == nil {
			t.Fatal("expected Enable to fail")
		}
		if err := b.Shutdown(); err != nil || calls() != "" {
			t.Fatalf("err %v, calls %q", err, calls())
		}
	})

	t.Run("daemontools", func(t *testing.T) {
		dir := t.TempDir()
		setServiceDir(t, dir)
		calls := stubCommands(t, dacLine, dir+": down 1 seconds")
		b := NewBridgeManager()
		if err := b.Enable(); err != nil {
			t.Fatal(err)
		}
		if err := b.Shutdown(); err != nil {
			t.Fatal(err)
		}
		want := "wpctl set-profile 103 0\nsvc -u " + dir + "\nsvc -d " + dir + "\nsvstat " + dir + "\nwpctl set-profile 103 1\n"
		if got := calls(); got != want {
			t.Fatalf("calls:\n%swant:\n%s", got, want)
		}
	})
}

// TestFallbackDropAndToken uses a mock Core that leaves v2 pending, accepts v1,
// and drops the v1 connection on demand.
func TestFallbackDropAndToken(t *testing.T) {
	drop := make(chan struct{})
	up := websocket.Upgrader{}
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		reply := func(verb, name, id, body string) {
			_ = conn.WriteMessage(websocket.BinaryMessage, []byte("MOO/1 "+verb+" "+name+"\nRequest-Id: "+id+"\nContent-Type: application/json\nContent-Length: "+itoa(len(body))+"\n\n"+body))
		}
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			msg, err := roon.ParseMooMessage(data)
			if err != nil {
				return
			}
			switch msg.Name {
			case "info":
				reply("COMPLETE", "Success", msg.RequestID, `{"core_id":"c1","display_name":"Core"}`)
			case "register":
				var ext roon.ExtensionInfo
				_ = msg.UnmarshalBody(&ext)
				if strings.HasSuffix(ext.ExtensionID, ".v2") {
					continue
				}
				reply("CONTINUE", "Registered", msg.RequestID, `{"core_id":"c1","display_name":"Core","token":"secret"}`)
			case "subscribe_zones":
				reply("CONTINUE", "Subscribed", msg.RequestID, `{"zones":[{"zone_id":"z1","display_name":"Z"}]}`)
				go func() { <-drop; conn.Close() }()
			}
		}
	}))
	defer core.Close()

	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"roonstate":{"tokens":{"c1":"old"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	client := roon.NewClient(roon.ExtensionInfo{ExtensionID: "x"}, cfg, nil)
	defer client.Stop()
	host, port, _ := strings.Cut(strings.TrimPrefix(core.URL, "http://"), ":")
	if err := client.ConnectDirect(host, port); err != nil {
		t.Fatal(err)
	}
	wait := func(want bool, limit time.Duration) {
		t.Helper()
		for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			paired, _, zones := client.GetStatusSnapshot()
			if paired == want && (len(zones) == 1) == want {
				return
			}
		}
		t.Fatalf("paired never became %v", want)
	}
	wait(true, 3*time.Second)

	if _, c, _ := client.GetStatusSnapshot(); c.Token != "" {
		t.Fatal("snapshot exposes the token")
	}
	if st, err := os.Stat(cfg); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v, err %v", st.Mode(), err)
	}
	if data, _ := os.ReadFile(cfg); !strings.Contains(string(data), "secret") {
		t.Fatal("token was not persisted")
	}

	drop <- struct{}{}
	wait(false, 3*time.Second)
	wait(true, 8*time.Second) // reconnects after fallbackRetryDelay
}
