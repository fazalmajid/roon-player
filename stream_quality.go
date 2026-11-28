package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type StreamQuality struct {
	Available  bool   `json:"available"`
	Active     bool   `json:"active"`
	SampleType string `json:"sample_type"` // e.g. "PCM", "DSD"
	SampleRate string `json:"sample_rate"` // e.g. "44"
	BitDepth   string `json:"bit_depth"`   // e.g. "16", "24"
	Channels   int    `json:"channels"`    // e.g. 2
	Summary    string `json:"summary"`     // e.g. "PCM 44/16" or "DSD64"
}

type raatSetupMsg struct {
	Request string `json:"request"`
	Format  struct {
		SampleType    string `json:"sample_type"`
		SampleRate    int    `json:"sample_rate"`
		BitsPerSample int    `json:"bits_per_sample"`
		Channels      int    `json:"channels"`
		SampleSubtype string `json:"sample_subtype"`
	} `json:"format"`
}

func GetStreamQuality() StreamQuality {
	alsaRate, alsaBits, alsaChannels, alsaFormat, alsaRunning := readALSAStreamParams()
	raatType, raatRate, raatBits, raatChannels, raatOK := readRAATLogParams()

	var rateHz, bits, channels int
	var sampleType string

	if alsaRunning && alsaRate > 0 {
		rateHz = alsaRate
		bits = alsaBits
		channels = alsaChannels
		if strings.Contains(strings.ToUpper(alsaFormat), "DSD") {
			sampleType = "DSD"
		} else {
			sampleType = "PCM"
		}
		if raatOK && raatRate == alsaRate && raatBits > 0 {
			bits = raatBits
			if raatType != "" {
				sampleType = strings.ToUpper(raatType)
			}
		}
	} else if raatOK && raatRate > 0 {
		rateHz = raatRate
		bits = raatBits
		channels = raatChannels
		sampleType = strings.ToUpper(raatType)
		if sampleType == "" {
			sampleType = "PCM"
		}
	}

	if rateHz <= 0 {
		return StreamQuality{}
	}

	summary := formatCompactQuality(sampleType, rateHz, bits)

	return StreamQuality{
		Available:  true,
		Active:     alsaRunning,
		SampleType: sampleType,
		SampleRate: strconv.Itoa(rateHz / 1000),
		BitDepth:   strconv.Itoa(bits),
		Channels:   channels,
		Summary:    summary,
	}
}

func formatCompactQuality(sampleType string, rateHz, bits int) string {
	if strings.EqualFold(sampleType, "DSD") {
		switch {
		case rateHz >= 22579200 || rateHz == 705600 || rateHz == 768000:
			return "DSD512"
		case rateHz >= 11289600 || rateHz == 352800 || rateHz == 384000:
			return "DSD256"
		case rateHz >= 5644800 || rateHz == 176400 || rateHz == 192000:
			return "DSD128"
		default:
			return "DSD64"
		}
	}
	rateK := rateHz / 1000
	if bits > 0 {
		return fmt.Sprintf("PCM %d/%d", rateK, bits)
	}
	return fmt.Sprintf("PCM %d", rateK)
}

func findXCoreProcDir() string {
	if _, err := os.Stat("/proc/asound/x20"); err == nil {
		return "/proc/asound/x20"
	}
	matches, _ := filepath.Glob("/proc/asound/card*")
	for _, cardDir := range matches {
		b, err := os.ReadFile(filepath.Join(cardDir, "stream0"))
		if err == nil && strings.Contains(string(b), "xCORE USB Audio 2.0") {
			return cardDir
		}
	}
	return ""
}

func readALSAStreamParams() (rate, bits, channels int, format string, running bool) {
	cardDir := findXCoreProcDir()
	if cardDir == "" {
		return 0, 0, 0, "", false
	}

	hwBytes, err := os.ReadFile(filepath.Join(cardDir, "pcm0p", "sub0", "hw_params"))
	if err != nil {
		return 0, 0, 0, "", false
	}
	hwStr := strings.TrimSpace(string(hwBytes))
	if hwStr == "" || hwStr == "closed" {
		return 0, 0, 0, "", false
	}

	running = true
	for _, line := range strings.Split(hwStr, "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.TrimSpace(parts[0])
		v := strings.TrimSpace(parts[1])
		switch k {
		case "format":
			format = v
			switch {
			case strings.Contains(v, "16"):
				bits = 16
			case strings.Contains(v, "24"):
				bits = 24
			case strings.Contains(v, "32"):
				bits = 32
			}
		case "channels":
			channels, _ = strconv.Atoi(v)
		case "rate":
			fields := strings.Fields(v)
			if len(fields) > 0 {
				rate, _ = strconv.Atoi(fields[0])
			}
		}
	}

	if streamBytes, err := os.ReadFile(filepath.Join(cardDir, "stream0")); err == nil {
		if altBits := parseStream0ActiveBits(string(streamBytes)); altBits > 0 {
			bits = altBits
		}
	}

	return rate, bits, channels, format, running
}

func parseStream0ActiveBits(stream0 string) int {
	lines := strings.Split(stream0, "\n")
	activeAltset := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Altset = ") {
			activeAltset = strings.TrimSpace(strings.TrimPrefix(trimmed, "Altset = "))
			break
		}
	}
	if activeAltset == "" {
		return 0
	}

	targetHeader := "Altset " + activeAltset
	inTarget := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Altset ") && !strings.HasPrefix(trimmed, "Altset =") {
			inTarget = (trimmed == targetHeader)
			continue
		}
		if inTarget && strings.HasPrefix(trimmed, "Bits:") {
			valStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "Bits:"))
			if b, err := strconv.Atoi(valStr); err == nil && b > 0 {
				return b
			}
		}
	}
	return 0
}

func readRAATLogParams() (sampleType string, rate, bits, channels int, ok bool) {
	data, err := os.ReadFile("/var/roon/RAATServer/Logs/RAATServer_log.txt")
	if err != nil {
		return "", 0, 0, 0, false
	}
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		idx := strings.Index(line, `{"request":"setup"`)
		if idx < 0 {
			continue
		}
		jsonPart := strings.TrimSpace(line[idx:])
		var msg raatSetupMsg
		if err := json.Unmarshal([]byte(jsonPart), &msg); err == nil && msg.Format.SampleRate > 0 {
			return msg.Format.SampleType, msg.Format.SampleRate, msg.Format.BitsPerSample, msg.Format.Channels, true
		}
	}
	return "", 0, 0, 0, false
}
