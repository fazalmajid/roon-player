package roon

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var roonLinkRegex = regexp.MustCompile(`\[\[[0-9]+\|([^\]]+)\]\]`)

func cleanRoonLinks(s string) string {
	return roonLinkRegex.ReplaceAllString(s, "$1")
}

const (
	ServiceRegistry   = "com.roonlabs.registry:1"
	ServiceTransport1 = "com.roonlabs.transport:1"
	ServiceTransport2 = "com.roonlabs.transport:2"
	ServiceImage      = "com.roonlabs.image:1"
	ServiceBrowse     = "com.roonlabs.browse:1"
	ServicePing       = "com.roonlabs.ping:1"
	ServicePairing    = "com.roonlabs.pairing:1"
	ServiceStatus     = "com.roonlabs.status:1"
)

const fallbackRetryDelay = 5 * time.Second

type ExtensionInfo struct {
	ExtensionID      string   `json:"extension_id"`
	DisplayName      string   `json:"display_name"`
	DisplayVersion   string   `json:"display_version"`
	Publisher        string   `json:"publisher"`
	Email            string   `json:"email"`
	Website          string   `json:"website,omitempty"`
	RequiredServices []string `json:"required_services"`
	OptionalServices []string `json:"optional_services"`
	ProvidedServices []string `json:"provided_services"`
	Token            string   `json:"token,omitempty"`
}

type PersistedState struct {
	Tokens         map[string]string `json:"tokens"`
	PairedCoreID   string            `json:"paired_core_id,omitempty"`
	SelectedZoneID string            `json:"selected_zone_id,omitempty"`
}

type Zone struct {
	ZoneID            string        `json:"zone_id"`
	DisplayName       string        `json:"display_name"`
	Outputs           []Output      `json:"outputs"`
	State             string        `json:"state"` // playing, paused, loading, stopped
	SeekPosition      *float64      `json:"seek_position,omitempty"`
	QueueTimeRemain   *float64      `json:"queue_time_remaining,omitempty"`
	QueueItemsRemain  *int          `json:"queue_items_remaining,omitempty"`
	IsPreviousAllowed bool          `json:"is_previous_allowed"`
	IsNextAllowed     bool          `json:"is_next_allowed"`
	IsPauseAllowed    bool          `json:"is_pause_allowed"`
	IsPlayAllowed     bool          `json:"is_play_allowed"`
	IsSeekAllowed     bool          `json:"is_seek_allowed"`
	Settings          *ZoneSettings `json:"settings,omitempty"`
	NowPlaying        *NowPlaying   `json:"now_playing,omitempty"`
}

type ZoneSettings struct {
	Loop      string `json:"loop"` // loop, loop_one, disabled
	Shuffle   bool   `json:"shuffle"`
	AutoRadio bool   `json:"auto_radio"`
}

type NowPlaying struct {
	SeekPosition *float64   `json:"seek_position,omitempty"`
	Length       *float64   `json:"length,omitempty"`
	ImageKey     string     `json:"image_key,omitempty"`
	OneLine      *LineInfo  `json:"one_line,omitempty"`
	TwoLine      *LineInfo2 `json:"two_line,omitempty"`
	ThreeLine    *LineInfo3 `json:"three_line,omitempty"`
}

type LineInfo struct {
	Line1 string `json:"line1"`
}

type LineInfo2 struct {
	Line1 string `json:"line1"`
	Line2 string `json:"line2,omitempty"`
}

type LineInfo3 struct {
	Line1 string `json:"line1"`
	Line2 string `json:"line2,omitempty"`
	Line3 string `json:"line3,omitempty"`
}

type Output struct {
	OutputID       string          `json:"output_id"`
	ZoneID         string          `json:"zone_id"`
	DisplayName    string          `json:"display_name"`
	State          string          `json:"state"`
	Volume         *OutputVolume   `json:"volume,omitempty"`
	SourceControls []SourceControl `json:"source_controls,omitempty"`
}

type OutputVolume struct {
	Type         string   `json:"type"` // number, db, incremental
	Min          *float64 `json:"min,omitempty"`
	Max          *float64 `json:"max,omitempty"`
	Value        *float64 `json:"value,omitempty"`
	Step         *float64 `json:"step,omitempty"`
	IsMuted      bool     `json:"is_muted"`
	HardLimitMin *float64 `json:"hard_limit_min,omitempty"`
	HardLimitMax *float64 `json:"hard_limit_max,omitempty"`
	SoftLimit    *float64 `json:"soft_limit,omitempty"`
}

type SourceControl struct {
	ControlKey      string `json:"control_key"`
	DisplayName     string `json:"display_name"`
	Status          string `json:"status"` // selected, deselected, standby, indeterminate
	SupportsStandby bool   `json:"supports_standby"`
}

type ZoneSeekChange struct {
	ZoneID              string   `json:"zone_id"`
	QueueItemsRemaining *int     `json:"queue_items_remaining,omitempty"`
	QueueTimeRemaining  *float64 `json:"queue_time_remaining,omitempty"`
	SecondsRemaining    *float64 `json:"seconds_remaining,omitempty"`
	SeekPosition        *float64 `json:"seek_position,omitempty"`
}

type ZonesPayload struct {
	Zones            []Zone           `json:"zones,omitempty"`
	ZonesAdded       []Zone           `json:"zones_added,omitempty"`
	ZonesChanged     []Zone           `json:"zones_changed,omitempty"`
	ZonesRemoved     []any            `json:"zones_removed,omitempty"`
	ZonesSeekChanged []ZoneSeekChange `json:"zones_seek_changed,omitempty"`
}

type QueueItem struct {
	QueueItemID int        `json:"queue_item_id"`
	Length      *float64   `json:"length,omitempty"`
	ImageKey    string     `json:"image_key,omitempty"`
	OneLine     *LineInfo  `json:"one_line,omitempty"`
	TwoLine     *LineInfo2 `json:"two_line,omitempty"`
	ThreeLine   *LineInfo3 `json:"three_line,omitempty"`
}

type QueueChange struct {
	Operation string      `json:"operation"` // "insert" or "remove"
	Index     int         `json:"index"`
	Items     []QueueItem `json:"items,omitempty"`
	Count     int         `json:"count,omitempty"`
}

type QueuePayload struct {
	Items   []QueueItem   `json:"items,omitempty"`
	Changes []QueueChange `json:"changes,omitempty"`
}

type BrowseList struct {
	Title         string `json:"title"`
	Count         int    `json:"count"`
	Subtitle      string `json:"subtitle,omitempty"`
	ImageKey      string `json:"image_key,omitempty"`
	Level         int    `json:"level"`
	DisplayOffset int    `json:"display_offset,omitempty"`
	Hint          string `json:"hint,omitempty"`
}

type BrowseInputPrompt struct {
	Prompt     string `json:"prompt"`
	Action     string `json:"action"`
	Value      string `json:"value,omitempty"`
	IsPassword bool   `json:"is_password,omitempty"`
}

type BrowseItem struct {
	Title       string             `json:"title"`
	Subtitle    string             `json:"subtitle,omitempty"`
	ImageKey    string             `json:"image_key,omitempty"`
	ItemKey     string             `json:"item_key,omitempty"`
	Hint        string             `json:"hint,omitempty"` // list, action_list, action, header
	InputPrompt *BrowseInputPrompt `json:"input_prompt,omitempty"`
}

type BrowseResult struct {
	Action  string      `json:"action"` // list, message, none, replace_item, remove_item
	Item    *BrowseItem `json:"item,omitempty"`
	List    *BrowseList `json:"list,omitempty"`
	Message string      `json:"message,omitempty"`
	IsError bool        `json:"is_error,omitempty"`
}

type LoadResult struct {
	Items  []BrowseItem `json:"items"`
	Offset int          `json:"offset"`
	List   BrowseList   `json:"list"`
}

type CoreInfo struct {
	CoreID           string   `json:"core_id"`
	DisplayName      string   `json:"display_name"`
	DisplayVersion   string   `json:"display_version"`
	Token            string   `json:"token,omitempty"`
	ProvidedServices []string `json:"provided_services,omitempty"`
	Host             string   `json:"host,omitempty"`
	Port             string   `json:"port,omitempty"`
	Authorized       bool     `json:"authorized"`
	BrowseAuthorized bool     `json:"browse_authorized"`
}

type subEntry struct {
	moo   *Moo
	reqID string
}

type Client struct {
	mu               sync.RWMutex
	extInfo          ExtensionInfo
	configPath       string
	state            PersistedState
	sood             *Sood
	soodConns        map[string]*Moo
	fallbackConns    map[string]*Moo
	discovered       map[string]*CoreInfo
	pairedCore       *CoreInfo
	pairedMoo        *Moo
	transportService string
	browseEnabled    bool
	browseHierarchy  string
	libAlbumsLoaded  bool
	libAlbumImages   map[string]bool
	libAlbumTitles   map[string]bool
	zones            map[string]Zone
	queueZoneID      string
	queueUnsub       func()
	queueItems       []QueueItem
	pairingSubs      map[string]subEntry
	statusSubs       map[string]subEntry
	statusMessage    string
	statusIsError    bool
	onChange         func()
	onSeekChange     func(zoneID string, seekPos float64)
}

func NewClient(ext ExtensionInfo, configPath string, onChange func()) *Client {
	ext.RequiredServices = []string{ServiceTransport2, ServiceImage, ServiceBrowse}
	ext.OptionalServices = []string{}
	ext.ProvidedServices = []string{ServicePairing, ServicePing, ServiceStatus}

	c := &Client{
		extInfo:          ext,
		configPath:       configPath,
		soodConns:        make(map[string]*Moo),
		fallbackConns:    make(map[string]*Moo),
		discovered:       make(map[string]*CoreInfo),
		transportService: ServiceTransport2,
		browseHierarchy:  "search",
		libAlbumImages:   make(map[string]bool),
		libAlbumTitles:   make(map[string]bool),
		zones:            make(map[string]Zone),
		pairingSubs:      make(map[string]subEntry),
		statusSubs:       make(map[string]subEntry),
		statusMessage:    "Roon Web Player active",
		onChange:         onChange,
	}
	c.loadState()
	return c
}

func (c *Client) SetOnSeekChange(fn func(zoneID string, seekPos float64)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onSeekChange = fn
}

func (c *Client) GetSelectedZoneID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state.SelectedZoneID
}

func (c *Client) SetSelectedZoneID(zoneID string) {
	if zoneID == "" {
		return
	}
	c.mu.Lock()
	if c.state.SelectedZoneID == zoneID {
		c.mu.Unlock()
		return
	}
	c.state.SelectedZoneID = zoneID
	c.saveState()
	c.mu.Unlock()
}

func (c *Client) loadState() {
	c.state.Tokens = make(map[string]string)
	data, err := os.ReadFile(c.configPath)
	if err != nil {
		return
	}
	var wrapper struct {
		RoonState *PersistedState   `json:"roonstate"`
		Tokens    map[string]string `json:"tokens"`
		Paired    string            `json:"paired_core_id"`
	}
	if err := json.Unmarshal(data, &wrapper); err == nil {
		if wrapper.RoonState != nil {
			c.state = *wrapper.RoonState
		} else if wrapper.Tokens != nil {
			c.state.Tokens = wrapper.Tokens
			c.state.PairedCoreID = wrapper.Paired
		}
	}
	if c.state.Tokens == nil {
		c.state.Tokens = make(map[string]string)
	}
}

func (c *Client) saveState() {
	if c.configPath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(c.configPath), 0o700)
	payload := map[string]any{
		"roonstate": c.state,
	}
	data, err := json.MarshalIndent(payload, "", "    ")
	if err != nil {
		return
	}
	// The file holds authorization tokens. WriteFile does not change the mode of
	// an existing file, so tighten files created by older versions first.
	_ = os.Chmod(c.configPath, 0o600)
	_ = os.WriteFile(c.configPath, data, 0o600)
}

func (c *Client) StartDiscovery() error {
	c.sood = NewSood(func(msg *SoodMessage) {
		if msg.Props["service_id"] != RoonServiceID {
			return
		}
		uniqueID := msg.Props["unique_id"]
		httpPort := msg.Props["http_port"]
		if uniqueID == "" || httpPort == "" {
			return
		}

		c.mu.Lock()
		if _, exists := c.soodConns[uniqueID]; exists {
			c.mu.Unlock()
			return
		}
		c.soodConns[uniqueID] = nil
		c.mu.Unlock()

		ip := normalizeLocalIP(msg.FromIP)
		log.Printf("Discovered Roon Core %s at %s:%s", uniqueID, ip, httpPort)
		go c.connectCore(uniqueID, ip, httpPort)
	})
	return c.sood.Start()
}

func (c *Client) ConnectDirect(host, port string) error {
	uniqueID := fmt.Sprintf("direct-%s-%s", host, port)
	c.mu.Lock()
	if existing, ok := c.soodConns[uniqueID]; ok && existing != nil {
		c.mu.Unlock()
		return nil
	}
	c.soodConns[uniqueID] = nil
	c.mu.Unlock()
	go c.connectCore(uniqueID, host, port)
	return nil
}

func (c *Client) Stop() {
	if c.sood != nil {
		c.sood.Stop()
	}
	c.mu.Lock()
	var conns []*Moo
	for _, m := range c.soodConns {
		if m != nil {
			conns = append(conns, m)
		}
	}
	for _, m := range c.fallbackConns {
		if m != nil {
			conns = append(conns, m)
		}
	}
	c.soodConns = make(map[string]*Moo)
	c.fallbackConns = make(map[string]*Moo)
	c.mu.Unlock()

	for _, m := range conns {
		m.Close()
	}
}

// clearPairedLocked drops the paired Core state if m is the connection in use.
// c.mu must be held.
func (c *Client) clearPairedLocked(m *Moo) {
	if c.pairedMoo != m {
		return
	}
	log.Printf("Lost connection to paired Roon Core")
	c.pairedMoo = nil
	c.pairedCore = nil
	c.browseEnabled = false
	c.zones = make(map[string]Zone)
	c.queueItems = nil
	c.queueZoneID = ""
	c.queueUnsub = nil
}

func (c *Client) connectCore(uniqueID, host, port string) {
	mooConn, err := DialMoo(host, port, func(m *Moo, msg *MooMessage) {
		c.handleIncomingRequest(m, msg)
	}, func(m *Moo) {
		c.mu.Lock()
		delete(c.soodConns, uniqueID)
		delete(c.discovered, uniqueID)
		// The fallback is only useful alongside this connection, and
		// rediscovery will open a new pair.
		fb := c.fallbackConns[uniqueID]
		delete(c.fallbackConns, uniqueID)
		c.clearPairedLocked(m)
		c.mu.Unlock()
		if fb != nil {
			fb.Close()
		}
		c.notifyChange()
	})
	if err != nil {
		log.Printf("Failed to connect to Roon Core %s:%s: %v", host, port, err)
		c.mu.Lock()
		delete(c.soodConns, uniqueID)
		c.mu.Unlock()
		return
	}

	c.mu.Lock()
	c.soodConns[uniqueID] = mooConn
	c.mu.Unlock()

	_ = mooConn.SendRequest(ServiceRegistry+"/info", nil, func(msg *MooMessage) {
		if msg == nil {
			return
		}
		var info CoreInfo
		if err := msg.UnmarshalBody(&info); err != nil {
			log.Printf("Failed to unmarshal core info: %v", err)
			return
		}
		info.Host = host
		info.Port = port
		info.Authorized = false

		c.mu.Lock()
		c.discovered[uniqueID] = &info
		regInfo := c.extInfo
		regInfo.ExtensionID = c.extInfo.ExtensionID + ".v2"
		v2Token := c.state.Tokens[info.CoreID+":v2"]
		v1Token := c.state.Tokens[info.CoreID]
		if v2Token != "" {
			regInfo.Token = v2Token
		}
		c.mu.Unlock()

		v2Registered := make(chan struct{})
		_ = mooConn.SendRequest(ServiceRegistry+"/register", regInfo, func(regMsg *MooMessage) {
			if regMsg == nil {
				return
			}
			if regMsg.Name == "Registered" {
				select {
				case <-v2Registered:
				default:
					close(v2Registered)
				}
				var regBody CoreInfo
				if err := regMsg.UnmarshalBody(&regBody); err != nil {
					log.Printf("Failed to unmarshal Registered body: %v", err)
					return
				}
				regBody.Host = host
				regBody.Port = port
				regBody.Authorized = true
				regBody.BrowseAuthorized = true

				c.mu.Lock()
				if fb := c.fallbackConns[uniqueID]; fb != nil {
					delete(c.fallbackConns, uniqueID)
					go fb.Close()
				}
				c.discovered[uniqueID] = &regBody
				if regBody.Token != "" {
					c.state.Tokens[regBody.CoreID+":v2"] = regBody.Token
				}
				c.mu.Unlock()

				c.onCoreRegistered(mooConn, regBody, ServiceTransport2, true)
			}
		})

		// If v2 does not register immediately and we have a saved v1 token, connect v1 as a fallback
		// so transport/zones work immediately while v2 awaits authorization in Roon -> Settings -> Extensions.
		go func() {
			select {
			case <-v2Registered:
				return
			case <-time.After(350 * time.Millisecond):
				if v1Token != "" {
					log.Printf("Connected to %q (%s:%s) — using existing v1 token while awaiting v2 (Queue & Search) authorization in Roon -> Settings -> Extensions", info.DisplayName, host, port)
					c.connectFallbackV1(mooConn, uniqueID, host, port, v1Token, v2Registered)
				} else {
					log.Printf("Connected to Roon Core %q (v%s) at %s:%s — waiting for authorization in Roon -> Settings -> Extensions", info.DisplayName, info.DisplayVersion, host, port)
					c.notifyChange()
				}
			}
		}()
	})
}

// connectFallbackV1 opens the transport:1 connection that accompanies main, the
// connection awaiting v2 authorization.
func (c *Client) connectFallbackV1(main *Moo, uniqueID, host, port, token string, v2Registered <-chan struct{}) {
	fbMoo, err := DialMoo(host, port, func(m *Moo, msg *MooMessage) {
		c.handleIncomingRequest(m, msg)
	}, func(m *Moo) {
		c.mu.Lock()
		// Deliberate closes remove the map entry first.
		unexpected := c.fallbackConns[uniqueID] == m
		if unexpected {
			delete(c.fallbackConns, uniqueID)
		}
		c.clearPairedLocked(m)
		c.mu.Unlock()
		c.notifyChange()
		if !unexpected {
			return
		}
		time.AfterFunc(fallbackRetryDelay, func() {
			select {
			case <-v2Registered:
				return
			default:
			}
			c.mu.RLock()
			current := c.soodConns[uniqueID] == main
			c.mu.RUnlock()
			if current {
				c.connectFallbackV1(main, uniqueID, host, port, token, v2Registered)
			}
		})
	})
	if err != nil {
		return
	}

	c.mu.Lock()
	select {
	case <-v2Registered:
		c.mu.Unlock()
		fbMoo.Close()
		return
	default:
	}
	c.fallbackConns[uniqueID] = fbMoo
	c.mu.Unlock()

	_ = fbMoo.SendRequest(ServiceRegistry+"/info", nil, func(msg *MooMessage) {
		if msg == nil {
			return
		}
		regInfo := ExtensionInfo{
			ExtensionID:      c.extInfo.ExtensionID,
			DisplayName:      c.extInfo.DisplayName + " (Transport)",
			DisplayVersion:   c.extInfo.DisplayVersion,
			Publisher:        c.extInfo.Publisher,
			Email:            c.extInfo.Email,
			RequiredServices: []string{ServiceTransport1, ServiceImage},
			OptionalServices: []string{},
			ProvidedServices: []string{ServicePairing, ServicePing, ServiceStatus},
			Token:            token,
		}
		_ = fbMoo.SendRequest(ServiceRegistry+"/register", regInfo, func(regMsg *MooMessage) {
			if regMsg == nil || regMsg.Name != "Registered" {
				return
			}
			select {
			case <-v2Registered:
				return
			default:
			}
			var regBody CoreInfo
			if err := regMsg.UnmarshalBody(&regBody); err != nil {
				return
			}
			regBody.Host = host
			regBody.Port = port
			regBody.Authorized = true
			regBody.BrowseAuthorized = false
			c.onCoreRegistered(fbMoo, regBody, ServiceTransport1, false)
		})
	})
}

func (c *Client) onCoreRegistered(m *Moo, reg CoreInfo, transportSvc string, browseOK bool) {
	log.Printf("Registered with Roon Core: %s (%s v%s) [transport=%s browse=%v]", reg.DisplayName, reg.CoreID, reg.DisplayVersion, transportSvc, browseOK)

	c.mu.Lock()
	if reg.Token != "" && !browseOK {
		c.state.Tokens[reg.CoreID] = reg.Token
	}
	if c.state.PairedCoreID == "" || c.pairedMoo == nil || browseOK {
		c.state.PairedCoreID = reg.CoreID
	}
	isPaired := c.state.PairedCoreID == reg.CoreID
	if isPaired {
		c.pairedCore = &reg
		c.pairedMoo = m
		c.transportService = transportSvc
		c.browseEnabled = browseOK
		c.queueZoneID = ""
		c.queueUnsub = nil
	}
	c.saveState()

	pairedID := c.state.PairedCoreID
	subs := make([]subEntry, 0, len(c.pairingSubs))
	for _, s := range c.pairingSubs {
		subs = append(subs, s)
	}
	c.mu.Unlock()

	for _, s := range subs {
		_ = s.moo.SendContinue(s.reqID, "Changed", map[string]any{
			"paired_core_id": pairedID,
		})
	}

	if isPaired {
		c.subscribeZones(m, transportSvc)
		if browseOK {
			go c.preloadLibraryAlbums()
		}
	}
	c.notifyChange()
}

func (c *Client) preloadLibraryAlbums() {
	_, err := c.Browse(map[string]any{
		"hierarchy": "albums",
		"pop_all":   true,
	})
	if err != nil {
		return
	}
	lRes, err := c.Load(map[string]any{
		"hierarchy": "albums",
		"offset":    0,
		"count":     5000,
	})
	if err != nil || lRes == nil {
		return
	}
	imgs := make(map[string]bool, len(lRes.Items))
	titles := make(map[string]bool, len(lRes.Items))
	for _, it := range lRes.Items {
		if it.ImageKey != "" {
			imgs[it.ImageKey] = true
		}
		if it.Title != "" {
			titles[strings.ToLower(strings.TrimSpace(it.Title))] = true
		}
	}
	c.mu.Lock()
	c.libAlbumImages = imgs
	c.libAlbumTitles = titles
	c.libAlbumsLoaded = true
	c.mu.Unlock()
}

func (c *Client) isLibraryAlbum(it BrowseItem) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.libAlbumsLoaded {
		return true
	}
	if it.ImageKey != "" && c.libAlbumImages[it.ImageKey] {
		return true
	}
	return c.libAlbumTitles[strings.ToLower(strings.TrimSpace(it.Title))]
}

func (c *Client) subscribeZones(m *Moo, transportSvc string) {
	_, err := m.Subscribe(transportSvc, "zones", nil, func(msg *MooMessage) {
		if msg == nil {
			return
		}
		var payload ZonesPayload
		if err := msg.UnmarshalBody(&payload); err != nil {
			log.Printf("Zones unmarshal error (%s): %v", msg.Name, err)
			return
		}

		c.mu.Lock()
		if c.pairedMoo != m {
			c.mu.Unlock()
			return
		}
		structuralChange := false
		var seekUpdates []ZoneSeekChange
		switch msg.Name {
		case "Subscribed":
			structuralChange = true
			c.zones = make(map[string]Zone)
			for _, z := range payload.Zones {
				c.zones[z.ZoneID] = z
			}
		case "Changed":
			if len(payload.ZonesRemoved) > 0 || len(payload.ZonesAdded) > 0 || len(payload.ZonesChanged) > 0 {
				structuralChange = true
			}
			for _, rem := range payload.ZonesRemoved {
				switch v := rem.(type) {
				case string:
					delete(c.zones, v)
				case map[string]any:
					if zid, ok := v["zone_id"].(string); ok {
						delete(c.zones, zid)
					}
				}
			}
			for _, z := range payload.ZonesAdded {
				c.zones[z.ZoneID] = z
			}
			for _, z := range payload.ZonesChanged {
				c.zones[z.ZoneID] = z
			}
			for _, sc := range payload.ZonesSeekChanged {
				if z, ok := c.zones[sc.ZoneID]; ok {
					z.SeekPosition = sc.SeekPosition
					if sc.QueueTimeRemaining != nil {
						z.QueueTimeRemain = sc.QueueTimeRemaining
					} else if sc.SecondsRemaining != nil {
						z.QueueTimeRemain = sc.SecondsRemaining
					}
					z.QueueItemsRemain = sc.QueueItemsRemaining
					if z.NowPlaying != nil && sc.SeekPosition != nil {
						z.NowPlaying.SeekPosition = sc.SeekPosition
					}
					c.zones[sc.ZoneID] = z
					seekUpdates = append(seekUpdates, sc)
				}
			}
		case "Unsubscribed":
			structuralChange = true
			c.zones = make(map[string]Zone)
		}
		seekCb := c.onSeekChange
		c.mu.Unlock()

		if structuralChange {
			c.notifyChange()
		} else if seekCb != nil {
			for _, sc := range seekUpdates {
				if sc.SeekPosition != nil {
					seekCb(sc.ZoneID, *sc.SeekPosition)
				}
			}
		}
	})
	if err != nil {
		log.Printf("Failed to subscribe to zones: %v", err)
	}
}

func (c *Client) EnsureQueueSubscription(zoneID string) {
	if zoneID == "" {
		return
	}
	c.mu.Lock()
	if c.pairedMoo == nil || c.transportService != ServiceTransport2 {
		c.mu.Unlock()
		return
	}
	if c.queueZoneID == zoneID {
		c.mu.Unlock()
		return
	}
	if c.queueUnsub != nil {
		oldUnsub := c.queueUnsub
		c.queueUnsub = nil
		go oldUnsub()
	}
	c.queueZoneID = zoneID
	c.queueItems = nil
	m := c.pairedMoo
	c.mu.Unlock()

	unsub, err := m.Subscribe(ServiceTransport2, "queue", map[string]any{
		"zone_or_output_id": zoneID,
		"max_item_count":    100,
	}, func(msg *MooMessage) {
		if msg == nil {
			return
		}
		var payload QueuePayload
		if err := msg.UnmarshalBody(&payload); err != nil {
			return
		}

		c.mu.Lock()
		if c.queueZoneID != zoneID {
			c.mu.Unlock()
			return
		}
		switch msg.Name {
		case "Subscribed":
			c.queueItems = payload.Items
		case "Changed":
			if len(payload.Changes) > 0 {
				items := append([]QueueItem(nil), c.queueItems...)
				for _, ch := range payload.Changes {
					switch ch.Operation {
					case "insert":
						idx := ch.Index
						if idx < 0 {
							idx = 0
						}
						if idx > len(items) {
							idx = len(items)
						}
						rear := append([]QueueItem(nil), items[idx:]...)
						items = append(items[:idx], ch.Items...)
						items = append(items, rear...)
					case "remove":
						idx := ch.Index
						if idx >= 0 && idx < len(items) {
							end := idx + ch.Count
							if end > len(items) {
								end = len(items)
							}
							items = append(items[:idx], items[end:]...)
						}
					}
				}
				c.queueItems = items
			} else if payload.Items != nil {
				c.queueItems = payload.Items
			}
		case "Unsubscribed":
			c.queueItems = nil
		}
		c.mu.Unlock()
		c.notifyChange()
	})
	if err == nil {
		c.mu.Lock()
		if c.queueZoneID == zoneID {
			c.queueUnsub = unsub
		} else if unsub != nil {
			go unsub()
		}
		c.mu.Unlock()
	}
}

func (c *Client) GetQueue(zoneID string) (items []QueueItem, supported bool) {
	c.mu.RLock()
	supported = c.browseEnabled && c.transportService == ServiceTransport2
	if c.queueZoneID == zoneID && len(c.queueItems) > 0 {
		items = make([]QueueItem, len(c.queueItems))
		copy(items, c.queueItems)
	}
	c.mu.RUnlock()
	return items, supported
}

func (c *Client) PlayFromHere(zoneOrOutputID string, queueItemID int) error {
	c.mu.RLock()
	m := c.pairedMoo
	svc := c.transportService
	c.mu.RUnlock()
	if m == nil {
		return fmt.Errorf("not connected to Roon Core")
	}
	return m.SendRequest(svc+"/play_from_here", map[string]any{
		"zone_or_output_id": zoneOrOutputID,
		"queue_item_id":     queueItemID,
	}, nil)
}

func (c *Client) Browse(opts map[string]any) (*BrowseResult, error) {
	c.mu.RLock()
	m := c.pairedMoo
	ok := c.browseEnabled
	c.mu.RUnlock()
	if m == nil || !ok {
		return nil, fmt.Errorf("browse service not yet authorized in Roon Settings -> Extensions")
	}

	ch := make(chan *MooMessage, 1)
	if err := m.SendRequest(ServiceBrowse+"/browse", opts, func(msg *MooMessage) {
		ch <- msg
	}); err != nil {
		return nil, err
	}

	select {
	case msg := <-ch:
		if msg == nil {
			return nil, fmt.Errorf("connection closed")
		}
		if msg.Name != "Success" {
			return nil, fmt.Errorf("browse error: %s", msg.Name)
		}
		var res BrowseResult
		if err := msg.UnmarshalBody(&res); err != nil {
			return nil, err
		}
		return &res, nil
	case <-time.After(10 * time.Second):
		return nil, fmt.Errorf("browse request timed out")
	}
}

func (c *Client) Load(opts map[string]any) (*LoadResult, error) {
	c.mu.RLock()
	m := c.pairedMoo
	ok := c.browseEnabled
	c.mu.RUnlock()
	if m == nil || !ok {
		return nil, fmt.Errorf("browse service not yet authorized in Roon Settings -> Extensions")
	}

	ch := make(chan *MooMessage, 1)
	if err := m.SendRequest(ServiceBrowse+"/load", opts, func(msg *MooMessage) {
		ch <- msg
	}); err != nil {
		return nil, err
	}

	select {
	case msg := <-ch:
		if msg == nil {
			return nil, fmt.Errorf("connection closed")
		}
		if msg.Name != "Success" {
			return nil, fmt.Errorf("load error: %s", msg.Name)
		}
		var res LoadResult
		if err := msg.UnmarshalBody(&res); err != nil {
			return nil, err
		}
		return &res, nil
	case <-time.After(10 * time.Second):
		return nil, fmt.Errorf("load request timed out")
	}
}

func (c *Client) getBrowseHierarchy() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.browseHierarchy == "" {
		return "search"
	}
	return c.browseHierarchy
}

func (c *Client) setBrowseHierarchy(h string) {
	c.mu.Lock()
	c.browseHierarchy = h
	c.mu.Unlock()
}

func (c *Client) filterAndFormatBrowseResult(res *LoadResult) *LoadResult {
	if res == nil {
		return nil
	}
	res.List.Subtitle = cleanRoonLinks(res.List.Subtitle)
	if len(res.Items) == 0 {
		return res
	}
	isAlbumsList := strings.EqualFold(res.List.Title, "Albums")
	filtered := make([]BrowseItem, 0, len(res.Items))
	for _, it := range res.Items {
		if it.InputPrompt != nil {
			continue
		}
		hasStreamingLink := strings.Contains(it.Subtitle, "[[")
		it.Subtitle = cleanRoonLinks(it.Subtitle)

		isQobuzAlbum := false
		if it.Hint == "list" && !strings.HasSuffix(it.Subtitle, "Results") && !strings.HasSuffix(it.Subtitle, "Result") && !strings.HasSuffix(it.Subtitle, "Albums") && !strings.HasSuffix(it.Subtitle, "Album") {
			if hasStreamingLink || (isAlbumsList && !c.isLibraryAlbum(it)) {
				isQobuzAlbum = true
			}
		}
		if isQobuzAlbum && !strings.HasSuffix(it.Title, "(Qobuz)") {
			it.Title = it.Title + " (Qobuz)"
		}
		filtered = append(filtered, it)
	}
	res.Items = filtered
	return res
}

func (c *Client) Search(zoneID, query string) (*LoadResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	c.setBrowseHierarchy("search")
	_, err := c.Browse(map[string]any{
		"hierarchy":         "search",
		"input":             query,
		"pop_all":           true,
		"zone_or_output_id": zoneID,
	})
	if err != nil {
		return nil, err
	}

	lRes, err := c.Load(map[string]any{
		"hierarchy": "search",
		"offset":    0,
		"count":     100,
	})
	if err != nil {
		return nil, err
	}
	return c.filterAndFormatBrowseResult(lRes), nil
}

func (c *Client) BrowseHome(zoneID string) (*LoadResult, error) {
	c.setBrowseHierarchy("browse")
	_, err := c.Browse(map[string]any{
		"hierarchy":         "browse",
		"pop_all":           true,
		"zone_or_output_id": zoneID,
	})
	if err != nil {
		return nil, err
	}
	lRes, err := c.Load(map[string]any{
		"hierarchy": "browse",
		"offset":    0,
		"count":     100,
	})
	return c.filterAndFormatBrowseResult(lRes), err
}

func (c *Client) BrowseBack(zoneID string) (*LoadResult, error) {
	h := c.getBrowseHierarchy()
	_, err := c.Browse(map[string]any{
		"hierarchy":         h,
		"pop_levels":        1,
		"zone_or_output_id": zoneID,
	})
	if err != nil {
		return nil, err
	}
	lRes, err := c.Load(map[string]any{
		"hierarchy": h,
		"offset":    0,
		"count":     100,
	})
	return c.filterAndFormatBrowseResult(lRes), err
}

func (c *Client) BrowseItem(zoneID, itemKey, input string) (*LoadResult, *BrowseResult, error) {
	h := c.getBrowseHierarchy()
	opts := map[string]any{
		"hierarchy":         h,
		"item_key":          itemKey,
		"zone_or_output_id": zoneID,
	}
	if input != "" {
		opts["input"] = input
	}
	bRes, err := c.Browse(opts)
	if err != nil {
		return nil, nil, err
	}
	if bRes.Action == "list" {
		lRes, err := c.Load(map[string]any{
			"hierarchy": h,
			"offset":    0,
			"count":     100,
		})
		if err != nil {
			return nil, bRes, err
		}
		// Unwrap Roon's single-item intermediate wrapper on tracks or albums
		if len(lRes.Items) == 1 && lRes.Items[0].ItemKey != "" &&
			(lRes.Items[0].Hint == "action_list" || (lRes.Items[0].Hint == "list" && lRes.Items[0].Title == lRes.List.Title)) {
			if bRes2, err2 := c.Browse(map[string]any{
				"hierarchy":         h,
				"item_key":          lRes.Items[0].ItemKey,
				"zone_or_output_id": zoneID,
			}); err2 == nil && bRes2.Action == "list" {
				if lRes2, err3 := c.Load(map[string]any{
					"hierarchy": h,
					"offset":    0,
					"count":     100,
				}); err3 == nil {
					lRes = lRes2
					bRes = bRes2
				}
			}
		}
		return c.filterAndFormatBrowseResult(lRes), bRes, nil
	}
	lRes, _ := c.Load(map[string]any{
		"hierarchy": h,
		"offset":    0,
		"count":     100,
	})
	return c.filterAndFormatBrowseResult(lRes), bRes, nil
}

// BrowsePlay selects itemKey and automatically resolves Roon's action_list to trigger "Play Now" / "Play".
func (c *Client) BrowsePlay(zoneID, itemKey string) (*LoadResult, string, error) {
	h := c.getBrowseHierarchy()
	pushedLevels := 0

	bRes, err := c.Browse(map[string]any{
		"hierarchy":         h,
		"item_key":          itemKey,
		"zone_or_output_id": zoneID,
	})
	if err != nil {
		return nil, "", err
	}
	if bRes.Action != "list" {
		msg := bRes.Message
		if msg == "" {
			msg = "Playback started"
		}
		lRes, _ := c.Load(map[string]any{"hierarchy": h, "offset": 0, "count": 100})
		return c.filterAndFormatBrowseResult(lRes), msg, nil
	}
	pushedLevels++

	lRes, err := c.Load(map[string]any{
		"hierarchy": h,
		"offset":    0,
		"count":     100,
	})
	if err != nil {
		return nil, "", err
	}

	// Up to 4 levels of action resolution (e.g. Album -> Wrapper -> "Play Album" -> "Play Now")
	for depth := 0; depth < 4 && lRes != nil; depth++ {
		var actionKey, actionTitle string
		for _, it := range lRes.Items {
			titleLower := strings.ToLower(it.Title)
			if it.Hint == "action" && (strings.Contains(titleLower, "play now") || titleLower == "play" || strings.HasPrefix(titleLower, "play ")) {
				actionKey = it.ItemKey
				actionTitle = it.Title
				break
			}
		}
		if actionKey == "" && lRes.List.Hint == "action_list" && len(lRes.Items) > 0 && lRes.Items[0].Hint == "action" {
			actionKey = lRes.Items[0].ItemKey
			actionTitle = lRes.Items[0].Title
		}
		if actionKey != "" {
			actBrowse, err := c.Browse(map[string]any{
				"hierarchy":         h,
				"item_key":          actionKey,
				"zone_or_output_id": zoneID,
			})
			if err != nil {
				return c.filterAndFormatBrowseResult(lRes), "", err
			}
			msg := "Playing: " + lRes.List.Title
			if actBrowse != nil && actBrowse.Message != "" {
				msg = actBrowse.Message
			} else if actionTitle != "" && lRes.List.Title == "" {
				msg = actionTitle
			}
			// Pop back to the list level where the user clicked Play
			if pushedLevels > 0 {
				_, _ = c.Browse(map[string]any{
					"hierarchy":         h,
					"pop_levels":        pushedLevels,
					"zone_or_output_id": zoneID,
				})
			}
			curLoad, _ := c.Load(map[string]any{
				"hierarchy": h,
				"offset":    0,
				"count":     100,
			})
			return c.filterAndFormatBrowseResult(curLoad), msg, nil
		}

		// Follow single-item wrapper or "Play Album" / "Play Artist" opener
		var nextKey string
		if len(lRes.Items) == 1 && (lRes.Items[0].Hint == "action_list" || lRes.Items[0].Hint == "list") {
			nextKey = lRes.Items[0].ItemKey
		} else {
			for _, it := range lRes.Items {
				titleLower := strings.ToLower(it.Title)
				if it.Hint == "action_list" && strings.HasPrefix(titleLower, "play") {
					nextKey = it.ItemKey
					break
				}
			}
		}
		if nextKey == "" {
			break
		}
		nextB, err := c.Browse(map[string]any{
			"hierarchy":         h,
			"item_key":          nextKey,
			"zone_or_output_id": zoneID,
		})
		if err != nil || nextB.Action != "list" {
			break
		}
		pushedLevels++
		lRes, err = c.Load(map[string]any{
			"hierarchy": h,
			"offset":    0,
			"count":     100,
		})
		if err != nil {
			break
		}
	}

	return c.filterAndFormatBrowseResult(lRes), "", nil
}

func (c *Client) handleIncomingRequest(m *Moo, msg *MooMessage) {
	switch msg.Service {
	case ServicePing:
		if msg.Name == "ping" {
			_ = m.SendComplete(msg.RequestID, "Success", nil)
			return
		}
	case ServicePairing:
		var body map[string]any
		_ = msg.UnmarshalBody(&body)
		subKey := fmt.Sprintf("%p:%v", m, body["subscription_key"])

		switch msg.Name {
		case "subscribe_pairing":
			c.mu.Lock()
			c.pairingSubs[subKey] = subEntry{moo: m, reqID: msg.RequestID}
			pairedID := c.state.PairedCoreID
			c.mu.Unlock()
			_ = m.SendContinue(msg.RequestID, "Subscribed", map[string]any{
				"paired_core_id": pairedID,
			})
			return
		case "unsubscribe_pairing":
			c.mu.Lock()
			delete(c.pairingSubs, subKey)
			c.mu.Unlock()
			_ = m.SendComplete(msg.RequestID, "Unsubscribed", nil)
			return
		case "get_pairing":
			c.mu.RLock()
			pairedID := c.state.PairedCoreID
			c.mu.RUnlock()
			_ = m.SendComplete(msg.RequestID, "Success", map[string]any{
				"paired_core_id": pairedID,
			})
			return
		case "pair":
			_ = m.SendComplete(msg.RequestID, "Success", nil)
			return
		}
	case ServiceStatus:
		var body map[string]any
		_ = msg.UnmarshalBody(&body)
		subKey := fmt.Sprintf("%p:%v", m, body["subscription_key"])

		switch msg.Name {
		case "subscribe_status":
			c.mu.Lock()
			c.statusSubs[subKey] = subEntry{moo: m, reqID: msg.RequestID}
			statusMsg := c.statusMessage
			isErr := c.statusIsError
			c.mu.Unlock()
			_ = m.SendContinue(msg.RequestID, "Subscribed", map[string]any{
				"message":  statusMsg,
				"is_error": isErr,
			})
			return
		case "unsubscribe_status":
			c.mu.Lock()
			delete(c.statusSubs, subKey)
			c.mu.Unlock()
			_ = m.SendComplete(msg.RequestID, "Unsubscribed", nil)
			return
		case "get_status":
			c.mu.RLock()
			statusMsg := c.statusMessage
			isErr := c.statusIsError
			c.mu.RUnlock()
			_ = m.SendComplete(msg.RequestID, "Success", map[string]any{
				"message":  statusMsg,
				"is_error": isErr,
			})
			return
		}
	}

	_ = m.SendComplete(msg.RequestID, "InvalidRequest", map[string]any{
		"error": fmt.Sprintf("unknown request: %s/%s", msg.Service, msg.Name),
	})
}

func (c *Client) notifyChange() {
	if c.onChange != nil {
		c.onChange()
	}
}

func (c *Client) GetStatusSnapshot() (paired bool, core *CoreInfo, zones []Zone) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	paired = c.pairedMoo != nil && c.pairedCore != nil
	if c.pairedCore != nil {
		cp := *c.pairedCore
		core = &cp
	} else {
		for _, dc := range c.discovered {
			if dc != nil {
				cp := *dc
				core = &cp
				break
			}
		}
	}
	// The snapshot is served over HTTP; never let the token out.
	if core != nil {
		core.Token = ""
	}
	zones = make([]Zone, 0, len(c.zones))
	for _, z := range c.zones {
		zones = append(zones, z)
	}
	sort.Slice(zones, func(i, j int) bool {
		return zones[i].DisplayName < zones[j].DisplayName
	})
	return paired, core, zones
}

func (c *Client) Control(zoneOrOutputID, control string) error {
	c.mu.RLock()
	m := c.pairedMoo
	svc := c.transportService
	c.mu.RUnlock()
	if m == nil {
		return fmt.Errorf("not connected to Roon Core")
	}
	return m.SendRequest(svc+"/control", map[string]any{
		"zone_or_output_id": zoneOrOutputID,
		"control":           control,
	}, nil)
}

func (c *Client) Seek(zoneOrOutputID, how string, seconds float64) error {
	c.mu.RLock()
	m := c.pairedMoo
	svc := c.transportService
	c.mu.RUnlock()
	if m == nil {
		return fmt.Errorf("not connected to Roon Core")
	}
	return m.SendRequest(svc+"/seek", map[string]any{
		"zone_or_output_id": zoneOrOutputID,
		"how":               how,
		"seconds":           seconds,
	}, nil)
}

func (c *Client) ChangeVolume(outputID, how string, value float64) error {
	c.mu.RLock()
	m := c.pairedMoo
	svc := c.transportService
	c.mu.RUnlock()
	if m == nil {
		return fmt.Errorf("not connected to Roon Core")
	}
	return m.SendRequest(svc+"/change_volume", map[string]any{
		"output_id": outputID,
		"how":       how,
		"value":     value,
	}, nil)
}

func (c *Client) Mute(outputID, how string) error {
	c.mu.RLock()
	m := c.pairedMoo
	svc := c.transportService
	c.mu.RUnlock()
	if m == nil {
		return fmt.Errorf("not connected to Roon Core")
	}
	return m.SendRequest(svc+"/mute", map[string]any{
		"output_id": outputID,
		"how":       how,
	}, nil)
}

func (c *Client) ChangeSettings(zoneOrOutputID string, settings map[string]any) error {
	c.mu.RLock()
	m := c.pairedMoo
	svc := c.transportService
	c.mu.RUnlock()
	if m == nil {
		return fmt.Errorf("not connected to Roon Core")
	}
	payload := make(map[string]any, len(settings)+1)
	for k, v := range settings {
		payload[k] = v
	}
	payload["zone_or_output_id"] = zoneOrOutputID
	return m.SendRequest(svc+"/change_settings", payload, nil)
}

func (c *Client) PauseAll() error {
	c.mu.RLock()
	m := c.pairedMoo
	svc := c.transportService
	c.mu.RUnlock()
	if m == nil {
		return fmt.Errorf("not connected to Roon Core")
	}
	return m.SendRequest(svc+"/pause_all", nil, nil)
}

func (c *Client) GetImage(imageKey, scale string, width, height int, format string) (string, []byte, error) {
	c.mu.RLock()
	m := c.pairedMoo
	c.mu.RUnlock()
	if m == nil {
		return "", nil, fmt.Errorf("not connected to Roon Core")
	}

	opts := map[string]any{
		"image_key": imageKey,
	}
	if scale != "" {
		opts["scale"] = scale
		if width > 0 {
			opts["width"] = width
		}
		if height > 0 {
			opts["height"] = height
		}
	}
	if format != "" {
		opts["format"] = format
	}

	type imgRes struct {
		contentType string
		data        []byte
		err         error
	}
	ch := make(chan imgRes, 1)

	err := m.SendRequest(ServiceImage+"/get_image", opts, func(msg *MooMessage) {
		if msg == nil {
			ch <- imgRes{err: fmt.Errorf("connection closed")}
			return
		}
		if msg.Name == "Success" {
			ch <- imgRes{contentType: msg.ContentType, data: msg.Body}
		} else {
			ch <- imgRes{err: fmt.Errorf("roon get_image: %s", msg.Name)}
		}
	})
	if err != nil {
		return "", nil, err
	}

	select {
	case res := <-ch:
		return res.contentType, res.data, res.err
	case <-time.After(10 * time.Second):
		return "", nil, fmt.Errorf("image request timed out")
	}
}

func normalizeLocalIP(ip string) string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ip
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				if ipnet.IP.String() == ip {
					return "127.0.0.1"
				}
			}
		}
	}
	return ip
}
