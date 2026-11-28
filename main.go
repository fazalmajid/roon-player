package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"roon-player/roon"
)

//go:embed web/*
var embeddedWeb embed.FS

type sseEvent struct {
	name string
	data string
}

type App struct {
	mu             sync.RWMutex
	roonClient     *roon.Client
	bridge         *BridgeManager
	tmpl           *template.Template
	selectedZoneID string
	sseClients     map[chan sseEvent]struct{}
	sseMu          sync.Mutex
	shutdownOnce   sync.Once
	quitCh         chan struct{}
}

type BrowseViewData struct {
	Authorized bool
	Result     *roon.LoadResult
	Message    string
	IsError    bool
}

type ViewData struct {
	IsPartial      bool
	Paired         bool
	Core           *roon.CoreInfo
	Zones          []roon.Zone
	SelectedZoneID string
	ActiveZone     *roon.Zone
	SeekPosition   int
	SeekLength     int
	Bridge         BridgeStatus
	StreamQuality  StreamQuality
	Queue          []roon.QueueItem
	QueueSupported bool
	Browse         BrowseViewData
}

func main() {
	noBrowser := flag.Bool("no-browser", false, "do not automatically open a browser window")
	portFlag := flag.Int("port", 0, "TCP port to listen on (0 for random available port)")
	flag.Parse()

	funcMap := template.FuncMap{
		"formatTime": func(sec int) string {
			if sec < 0 {
				sec = 0
			}
			hrs := sec / 3600
			mins := (sec % 3600) / 60
			secs := sec % 60
			if hrs > 0 {
				return fmt.Sprintf("%d:%02d:%02d", hrs, mins, secs)
			}
			return fmt.Sprintf("%d:%02d", mins, secs)
		},
		"formatVolume": func(v *roon.OutputVolume) string {
			if v == nil || v.Value == nil {
				return "—"
			}
			val := *v.Value
			var formatted string
			if math.Mod(val, 1.0) == 0 {
				formatted = fmt.Sprintf("%.0f", val)
			} else {
				formatted = fmt.Sprintf("%.1f", val)
			}
			if v.Type == "db" {
				return formatted + " dB"
			}
			return formatted
		},
		"derefFloat": func(p *float64, fallback float64) float64 {
			if p == nil {
				return fallback
			}
			return *p
		},
		"roundFloat": func(p *float64) int {
			if p == nil {
				return 0
			}
			return int(math.Round(*p))
		},
		"add": func(a, b int) int {
			return a + b
		},
		"isCategoryFolder": func(it roon.BrowseItem) bool {
			return strings.HasSuffix(it.Subtitle, "Results") || strings.HasSuffix(it.Subtitle, "Result")
		},
	}

	tmpl, err := template.New("").Funcs(funcMap).ParseFS(embeddedWeb, "web/index.html", "web/player.html", "web/browse.html")
	if err != nil {
		log.Fatalf("Failed to parse embedded templates: %v", err)
	}

	app := &App{
		bridge:     NewBridgeManager(),
		tmpl:       tmpl,
		sseClients: make(map[chan sseEvent]struct{}),
		quitCh:     make(chan struct{}),
	}

	configPath := resolveConfigPath()
	app.roonClient = roon.NewClient(roon.ExtensionInfo{
		ExtensionID:    "com.local.roon.webplayer",
		DisplayName:    "Roon Web Player",
		DisplayVersion: "1.1.0",
		Publisher:      "Roon Web Player",
		Email:          "local@roonplayer.local",
	}, configPath, func() {
		app.broadcastSSE("player-update", "{}")
	})
	app.selectedZoneID = app.roonClient.GetSelectedZoneID()

	app.roonClient.SetOnSeekChange(func(zoneID string, seekPos float64) {
		payload, _ := json.Marshal(map[string]any{
			"zone_id":       zoneID,
			"seek_position": int(math.Round(seekPos)),
		})
		app.broadcastSSE("seek-update", string(payload))
	})

	// Ensure cleanup disables RoonBridge at the end
	defer app.cleanup()

	// Start RoonBridge concurrently using commands from roon.sh
	go func() {
		if err := app.bridge.Enable(); err != nil {
			log.Printf("RoonBridge enable warning: %v", err)
		}
		app.broadcastSSE("player-update", "{}")
	}()

	// Start Roon Core SOOD discovery
	if err := app.roonClient.StartDiscovery(); err != nil {
		log.Printf("Failed to start Roon discovery: %v", err)
	}

	handler, err := app.routes()
	if err != nil {
		log.Fatalf("Failed to access embedded web fs: %v", err)
	}

	listenAddr := fmt.Sprintf("127.0.0.1:%d", *portFlag)
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Fatalf("Failed to listen on %s: %v", listenAddr, err)
	}
	actualPort := listener.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://127.0.0.1:%d", actualPort)
	log.Printf("Roon Web Player listening on %s", url)

	srv := &http.Server{
		Handler: handler,
	}

	go func() {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP server error: %v", err)
		}
	}()

	if !*noBrowser {
		go openBrowser(url)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

	select {
	case sig := <-sigCh:
		log.Printf("Received signal %v, shutting down...", sig)
		app.triggerQuit()
	case <-app.quitCh:
		log.Printf("Shutdown requested via UI, shutting down...")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)

	app.cleanup()
}

// routes builds the HTTP handler. Anything that changes state must be POST:
// cross-origin protection lets safe methods through.
func (a *App) routes() (http.Handler, error) {
	webSub, err := fs.Sub(embeddedWeb, "web")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(webSub))))
	mux.HandleFunc("GET /{$}", a.handleIndex)
	mux.HandleFunc("GET /ui/player", a.handleUIPlayer)
	mux.HandleFunc("GET /api/events", a.handleSSE)
	mux.HandleFunc("GET /api/state", a.handleStateJSON)
	mux.HandleFunc("GET /api/image", a.handleImage)
	mux.HandleFunc("POST /api/control", a.handleControl)
	mux.HandleFunc("POST /api/seek", a.handleSeek)
	mux.HandleFunc("POST /api/volume", a.handleVolume)
	mux.HandleFunc("POST /api/mute", a.handleMute)
	mux.HandleFunc("POST /api/settings", a.handleSettings)
	mux.HandleFunc("POST /api/select-zone", a.handleSelectZone)
	mux.HandleFunc("POST /api/queue/play", a.handleQueuePlay)
	mux.HandleFunc("POST /api/browse/search", a.handleBrowseSearch)
	mux.HandleFunc("POST /api/browse/home", a.handleBrowseHome)
	mux.HandleFunc("POST /api/browse/back", a.handleBrowseBack)
	mux.HandleFunc("POST /api/browse/item", a.handleBrowseItem)
	mux.HandleFunc("POST /api/browse/play", a.handleBrowsePlay)
	mux.HandleFunc("POST /api/bridge", a.handleBridge)
	mux.HandleFunc("POST /api/connect", a.handleConnect)
	mux.HandleFunc("POST /api/quit", a.handleQuit)
	return requireLocalHost(http.NewCrossOriginProtection().Handler(mux)), nil
}

// requireLocalHost rejects requests whose Host is not a loopback name, which
// defeats DNS rebinding.
func requireLocalHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		switch strings.ToLower(host) {
		case "127.0.0.1", "localhost":
			next.ServeHTTP(w, r)
		default:
			http.Error(w, "forbidden host", http.StatusForbidden)
		}
	})
}

func (a *App) triggerQuit() {
	select {
	case <-a.quitCh:
	default:
		close(a.quitCh)
	}
}

func (a *App) cleanup() {
	a.shutdownOnce.Do(func() {
		log.Println("Stopping Roon Core connections and disabling RoonBridge...")
		if a.roonClient != nil {
			a.roonClient.Stop()
		}
		if a.bridge != nil {
			if err := a.bridge.Shutdown(); err != nil {
				log.Printf("RoonBridge disable warning: %v", err)
			}
		}
	})
}

func zoneHasXCore(z roon.Zone) bool {
	nameLower := strings.ToLower(z.DisplayName)
	if strings.Contains(nameLower, "xcore") || strings.Contains(nameLower, "usb") || strings.Contains(nameLower, "questyle") {
		return true
	}
	for _, out := range z.Outputs {
		outLower := strings.ToLower(out.DisplayName)
		if strings.Contains(outLower, "xcore") || strings.Contains(outLower, "usb") {
			return true
		}
		for _, sc := range out.SourceControls {
			scLower := strings.ToLower(sc.DisplayName)
			if strings.Contains(scLower, "xcore") || strings.Contains(scLower, "usb") {
				return true
			}
		}
	}
	return false
}

func (a *App) buildViewData(isPartial bool) ViewData {
	paired, core, zones := a.roonClient.GetStatusSnapshot()
	bridgeStatus := a.bridge.Status()

	a.mu.Lock()
	selID := a.selectedZoneID
	var activeZone *roon.Zone

	for i := range zones {
		if zones[i].ZoneID == selID {
			activeZone = &zones[i]
			break
		}
	}

	if activeZone == nil && len(zones) > 0 {
		for i := range zones {
			if zoneHasXCore(zones[i]) {
				activeZone = &zones[i]
				break
			}
		}
		if activeZone == nil {
			for i := range zones {
				if zones[i].State == "playing" {
					activeZone = &zones[i]
					break
				}
			}
		}
		if activeZone == nil {
			activeZone = &zones[0]
		}
		selID = activeZone.ZoneID
		if a.selectedZoneID == "" {
			a.selectedZoneID = selID
			a.roonClient.SetSelectedZoneID(selID)
		}
	}
	a.mu.Unlock()

	if selID != "" {
		a.roonClient.EnsureQueueSubscription(selID)
	}
	queueItems, queueSupported := a.roonClient.GetQueue(selID)

	var seekPos, seekLen int
	if activeZone != nil {
		if activeZone.SeekPosition != nil {
			seekPos = int(math.Round(*activeZone.SeekPosition))
		} else if activeZone.NowPlaying != nil && activeZone.NowPlaying.SeekPosition != nil {
			seekPos = int(math.Round(*activeZone.NowPlaying.SeekPosition))
		}
		if activeZone.NowPlaying != nil && activeZone.NowPlaying.Length != nil {
			seekLen = int(math.Round(*activeZone.NowPlaying.Length))
		}
	}

	browseAuth := core != nil && core.BrowseAuthorized

	return ViewData{
		IsPartial:      isPartial,
		Paired:         paired,
		Core:           core,
		Zones:          zones,
		SelectedZoneID: selID,
		ActiveZone:     activeZone,
		SeekPosition:   seekPos,
		SeekLength:     seekLen,
		Bridge:         bridgeStatus,
		StreamQuality:  GetStreamQuality(),
		Queue:          queueItems,
		QueueSupported: queueSupported,
		Browse: BrowseViewData{
			Authorized: browseAuth,
		},
	}
}

func (a *App) activeZoneID() string {
	data := a.buildViewData(false)
	return data.SelectedZoneID
}

func (a *App) renderPlayerPartial(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	data := a.buildViewData(true)
	if err := a.tmpl.ExecuteTemplate(w, "player", data); err != nil {
		log.Printf("Template render error: %v", err)
	}
}

func (a *App) renderBrowsePartial(w http.ResponseWriter, bdata BrowseViewData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	if err := a.tmpl.ExecuteTemplate(w, "browse", bdata); err != nil {
		log.Printf("Browse template render error: %v", err)
	}
}

func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	data := a.buildViewData(false)
	if err := a.tmpl.ExecuteTemplate(w, "index.html", data); err != nil {
		log.Printf("Index template error: %v", err)
	}
}

func (a *App) handleUIPlayer(w http.ResponseWriter, r *http.Request) {
	a.renderPlayerPartial(w)
}

func (a *App) handleStateJSON(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(a.buildViewData(false))
}

func (a *App) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan sseEvent, 16)
	a.sseMu.Lock()
	a.sseClients[ch] = struct{}{}
	a.sseMu.Unlock()

	defer func() {
		a.sseMu.Lock()
		delete(a.sseClients, ch)
		a.sseMu.Unlock()
	}()

	// Initial sync event so newly connected browsers immediately get latest state
	_, _ = fmt.Fprintf(w, "event: player-update\ndata: {}\n\n")
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.quitCh:
			return
		case ev := <-ch:
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, ev.data)
			flusher.Flush()
		}
	}
}

func (a *App) broadcastSSE(name, data string) {
	a.sseMu.Lock()
	defer a.sseMu.Unlock()
	ev := sseEvent{name: name, data: data}
	for ch := range a.sseClients {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (a *App) handleImage(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if key == "" {
		http.Error(w, "missing key", http.StatusBadRequest)
		return
	}
	scale := r.URL.Query().Get("scale")
	width, _ := strconv.Atoi(r.URL.Query().Get("width"))
	height, _ := strconv.Atoi(r.URL.Query().Get("height"))
	format := r.URL.Query().Get("format")

	ct, data, err := a.roonClient.GetImage(key, scale, width, height, format)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (a *App) handleControl(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	zoneID := r.FormValue("zone_id")
	control := r.FormValue("control")
	if zoneID != "" && control != "" {
		if err := a.roonClient.Control(zoneID, control); err != nil {
			log.Printf("Control error: %v", err)
		}
		time.Sleep(60 * time.Millisecond)
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleSeek(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	zoneID := r.FormValue("zone_id")
	how := r.FormValue("how")
	if how == "" {
		how = "absolute"
	}
	sec, err := strconv.ParseFloat(r.FormValue("seconds"), 64)
	if err == nil && zoneID != "" {
		if err := a.roonClient.Seek(zoneID, how, sec); err != nil {
			log.Printf("Seek error: %v", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleVolume(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	outputID := r.FormValue("output_id")
	how := r.FormValue("how")
	if how == "" {
		how = "absolute"
	}
	val, err := strconv.ParseFloat(r.FormValue("value"), 64)
	if err == nil && outputID != "" {
		if err := a.roonClient.ChangeVolume(outputID, how, val); err != nil {
			log.Printf("Volume error: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleMute(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	outputID := r.FormValue("output_id")
	how := r.FormValue("how")
	if outputID != "" && how != "" {
		if err := a.roonClient.Mute(outputID, how); err != nil {
			log.Printf("Mute error: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	zoneID := r.FormValue("zone_id")
	setting := r.FormValue("setting")
	val := r.FormValue("value")
	if zoneID != "" && setting != "" {
		payload := make(map[string]any)
		switch setting {
		case "shuffle", "auto_radio":
			payload[setting] = (val == "true")
		case "loop":
			payload["loop"] = val
		}
		if err := a.roonClient.ChangeSettings(zoneID, payload); err != nil {
			log.Printf("ChangeSettings error: %v", err)
		}
		time.Sleep(60 * time.Millisecond)
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleSelectZone(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	zoneID := r.FormValue("zone_id")
	if zoneID != "" {
		a.mu.Lock()
		a.selectedZoneID = zoneID
		a.mu.Unlock()
		a.roonClient.SetSelectedZoneID(zoneID)
		a.roonClient.EnsureQueueSubscription(zoneID)
		time.Sleep(40 * time.Millisecond)
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleQueuePlay(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	zoneID := r.FormValue("zone_id")
	if zoneID == "" {
		zoneID = a.activeZoneID()
	}
	qid, err := strconv.Atoi(r.FormValue("queue_item_id"))
	if err == nil && zoneID != "" {
		if err := a.roonClient.PlayFromHere(zoneID, qid); err != nil {
			log.Printf("PlayFromHere error: %v", err)
		}
		time.Sleep(60 * time.Millisecond)
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleBrowseSearch(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	query := r.FormValue("query")
	zoneID := a.activeZoneID()
	_, core, _ := a.roonClient.GetStatusSnapshot()
	if core == nil || !core.BrowseAuthorized {
		a.renderBrowsePartial(w, BrowseViewData{Authorized: false})
		return
	}
	lRes, err := a.roonClient.Search(zoneID, query)
	if err != nil {
		a.renderBrowsePartial(w, BrowseViewData{
			Authorized: true,
			Message:    err.Error(),
			IsError:    true,
		})
		return
	}
	a.renderBrowsePartial(w, BrowseViewData{
		Authorized: true,
		Result:     lRes,
	})
}

func (a *App) handleBrowseHome(w http.ResponseWriter, r *http.Request) {
	_, core, _ := a.roonClient.GetStatusSnapshot()
	if core == nil || !core.BrowseAuthorized {
		a.renderBrowsePartial(w, BrowseViewData{Authorized: false})
		return
	}
	a.renderBrowsePartial(w, BrowseViewData{
		Authorized: true,
	})
}

func (a *App) handleBrowseBack(w http.ResponseWriter, r *http.Request) {
	zoneID := a.activeZoneID()
	_, core, _ := a.roonClient.GetStatusSnapshot()
	if core == nil || !core.BrowseAuthorized {
		a.renderBrowsePartial(w, BrowseViewData{Authorized: false})
		return
	}
	lRes, err := a.roonClient.BrowseBack(zoneID)
	if err != nil {
		a.renderBrowsePartial(w, BrowseViewData{
			Authorized: true,
		})
		return
	}
	a.renderBrowsePartial(w, BrowseViewData{
		Authorized: true,
		Result:     lRes,
	})
}

func (a *App) handleBrowseItem(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	itemKey := r.FormValue("item_key")
	input := r.FormValue("input")
	zoneID := a.activeZoneID()
	_, core, _ := a.roonClient.GetStatusSnapshot()
	if core == nil || !core.BrowseAuthorized {
		a.renderBrowsePartial(w, BrowseViewData{Authorized: false})
		return
	}
	lRes, bRes, err := a.roonClient.BrowseItem(zoneID, itemKey, input)
	if err != nil {
		a.renderBrowsePartial(w, BrowseViewData{
			Authorized: true,
			Message:    err.Error(),
			IsError:    true,
		})
		return
	}
	var msg string
	var isErr bool
	if bRes != nil && bRes.Message != "" {
		msg = bRes.Message
		isErr = bRes.IsError
	}
	a.renderBrowsePartial(w, BrowseViewData{
		Authorized: true,
		Result:     lRes,
		Message:    msg,
		IsError:    isErr,
	})
}

func (a *App) handleBrowsePlay(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	itemKey := r.FormValue("item_key")
	zoneID := a.activeZoneID()
	_, core, _ := a.roonClient.GetStatusSnapshot()
	if core == nil || !core.BrowseAuthorized {
		a.renderBrowsePartial(w, BrowseViewData{Authorized: false})
		return
	}
	lRes, msg, err := a.roonClient.BrowsePlay(zoneID, itemKey)
	if err != nil {
		a.renderBrowsePartial(w, BrowseViewData{
			Authorized: true,
			Result:     lRes,
			Message:    err.Error(),
			IsError:    true,
		})
		return
	}
	a.renderBrowsePartial(w, BrowseViewData{
		Authorized: true,
		Result:     lRes,
		Message:    msg,
	})
}

func (a *App) handleBridge(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	mode := r.FormValue("mode")
	switch mode {
	case "on":
		_ = a.bridge.Enable()
	case "off":
		_ = a.bridge.Disable()
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleConnect(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	host := strings.TrimSpace(r.FormValue("host"))
	port := strings.TrimSpace(r.FormValue("port"))
	if host != "" && port != "" {
		_ = a.roonClient.ConnectDirect(host, port)
		time.Sleep(150 * time.Millisecond)
	}
	a.renderPlayerPartial(w)
}

func (a *App) handleQuit(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	a.triggerQuit()
}

func resolveConfigPath() string {
	if _, err := os.Stat("config.json"); err == nil {
		return "config.json"
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "config.json"
	}
	newPath := filepath.Join(cfgDir, "roon-web-player", "config.json")
	if _, err := os.Stat(newPath); os.IsNotExist(err) {
		oldPath := filepath.Join(cfgDir, "roon-player", "config.json")
		if data, readErr := os.ReadFile(oldPath); readErr == nil {
			_ = os.MkdirAll(filepath.Dir(newPath), 0700)
			_ = os.WriteFile(newPath, data, 0600)
		}
	}
	return newPath
}

func openBrowser(url string) {
	var cmds [][]string
	switch runtime.GOOS {
	case "darwin":
		cmds = [][]string{{"open", url}}
	case "windows":
		cmds = [][]string{{"rundll32", "url.dll,FileProtocolHandler", url}}
	default:
		cmds = [][]string{
			{"xdg-open", url},
			{"sensible-browser", url},
			{"x-www-browser", url},
		}
	}
	for _, args := range cmds {
		if path, err := exec.LookPath(args[0]); err == nil {
			cmd := exec.Command(path, args[1:]...)
			if err := cmd.Start(); err == nil {
				return
			}
		}
	}
	log.Printf("Open your browser to: %s", url)
}
