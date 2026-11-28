package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const roonServiceName = "roonbridge"

// roonServiceDir is the daemontools service directory. If it exists, RoonBridge
// is controlled with svc instead of systemctl.
var roonServiceDir = "/service/roonbridge"

var (
	xcoreLineRegex = regexp.MustCompile(`xCORE USB Audio 2\.0.*\[alsa\]`)
	firstNumRegex  = regexp.MustCompile(`[0-9]+`)
)

type BridgeStatus struct {
	Active  bool   `json:"active"`
	XCoreID string `json:"xcore_id,omitempty"`
	Message string `json:"message"`
	Error   string `json:"error,omitempty"`
}

type BridgeManager struct {
	mu     sync.Mutex
	status BridgeStatus
	owned  bool // Enable has changed something that Disable must undo
	closed bool // Shutdown has run; Enable must not run again
}

func NewBridgeManager() *BridgeManager {
	return &BridgeManager{
		status: BridgeStatus{
			Message: "Initializing RoonBridge...",
		},
	}
}

// runService starts or stops RoonBridge through sudo.
func runService(start bool) error {
	st, err := os.Stat(roonServiceDir)
	daemontools := err == nil && st.IsDir()

	var args []string
	switch {
	case daemontools && start:
		args = []string{"svc", "-u", roonServiceDir}
	case daemontools:
		args = []string{"svc", "-d", roonServiceDir}
	case start:
		args = []string{"systemctl", "start", roonServiceName}
	default:
		args = []string{"systemctl", "stop", roonServiceName}
	}
	if out, err := exec.Command("sudo", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("sudo %s failed: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	if daemontools && !start {
		return waitServiceDown()
	}
	return nil
}

// waitServiceDown waits for RoonBridge to release the DAC, as svc -d returns
// immediately.
func waitServiceDown() error {
	var last string
	for i := 0; i < 25; i++ {
		out, err := exec.Command("sudo", "svstat", roonServiceDir).CombinedOutput()
		last = strings.TrimSpace(string(out))
		if err != nil {
			return fmt.Errorf("sudo svstat %s failed: %w (%s)", roonServiceDir, err, last)
		}
		if strings.Contains(last, ": down") {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("%s did not stop: %s", roonServiceName, last)
}

func findXCoreID() (string, error) {
	out, err := exec.Command("wpctl", "status").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("wpctl status failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		if xcoreLineRegex.MatchString(line) {
			id := firstNumRegex.FindString(line)
			if id != "" {
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("xCORE USB Audio 2.0 not found in wpctl status")
}

// Enable runs the "on" commands from roon.sh:
// 1. Find xCORE USB Audio 2.0 ID via wpctl status
// 2. wpctl set-profile "$ID" 0
// 3. start roonbridge
func (b *BridgeManager) Enable() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return fmt.Errorf("shutting down")
	}

	id, err := findXCoreID()
	if err != nil {
		b.status = BridgeStatus{
			Active:  false,
			Message: "Failed to enable RoonBridge",
			Error:   err.Error(),
		}
		return err
	}

	b.owned = true
	if out, err := exec.Command("wpctl", "set-profile", id, "0").CombinedOutput(); err != nil {
		errMsg := fmt.Sprintf("wpctl set-profile %s 0 failed: %v (%s)", id, err, strings.TrimSpace(string(out)))
		b.status = BridgeStatus{
			Active:  false,
			XCoreID: id,
			Message: "Failed to set PipeWire profile",
			Error:   errMsg,
		}
		return fmt.Errorf("%s", errMsg)
	}

	if err := runService(true); err != nil {
		errMsg := err.Error()
		b.status = BridgeStatus{
			Active:  false,
			XCoreID: id,
			Message: "Failed to start roonbridge service",
			Error:   errMsg,
		}
		return fmt.Errorf("%s", errMsg)
	}

	msg := fmt.Sprintf("Roon mode: xCORE (id=%s) set to off profile, RoonBridge started", id)
	log.Println(msg)
	b.status = BridgeStatus{
		Active:  true,
		XCoreID: id,
		Message: msg,
	}
	return nil
}

// Disable runs the "off" commands from roon.sh:
// 1. stop roonbridge
// 2. Find xCORE USB Audio 2.0 ID via wpctl status
// 3. wpctl set-profile "$ID" 1
func (b *BridgeManager) Disable() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.disableLocked()
}

// Shutdown undoes Enable and prevents it from running again. If Enable never
// got as far as changing anything, RoonBridge and the profile are left alone.
func (b *BridgeManager) Shutdown() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if !b.owned {
		return nil
	}
	return b.disableLocked()
}

func (b *BridgeManager) disableLocked() error {
	var errs []string

	if err := runService(false); err != nil {
		errs = append(errs, err.Error())
	}

	id, err := findXCoreID()
	if err != nil {
		errs = append(errs, err.Error())
	} else {
		if out, err := exec.Command("wpctl", "set-profile", id, "1").CombinedOutput(); err != nil {
			errs = append(errs, fmt.Sprintf("wpctl set-profile %s 1 failed: %v (%s)", id, err, strings.TrimSpace(string(out))))
		}
	}

	if len(errs) > 0 {
		errStr := strings.Join(errs, "; ")
		b.status = BridgeStatus{
			Active:  false,
			XCoreID: id,
			Message: "PipeWire mode restore encountered issues",
			Error:   errStr,
		}
		return fmt.Errorf("%s", errStr)
	}

	b.owned = false
	msg := fmt.Sprintf("PipeWire mode: xCORE (id=%s) restored to analog-stereo, RoonBridge stopped", id)
	log.Println(msg)
	b.status = BridgeStatus{
		Active:  false,
		XCoreID: id,
		Message: msg,
	}
	return nil
}

func (b *BridgeManager) Status() BridgeStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status
}
