//go:build windows

package main

// Keeps a copy of the image sent to the screen (the keyboard can't return it) and exports it.

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/lxn/win"
)

// ScreenMeta is the original file sent by the UI along with the frames.
type ScreenMeta struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Fit  string `json:"fit"`
	Step int    `json:"step"` // 1 = every frame, 2 = every other frame…
	Data string `json:"data"` // base64
}

type ScreenInfo struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Fit    string `json:"fit"`
	Step   int    `json:"step"`
	Frames int    `json:"frames"`
	Delay  int    `json:"delay"`
	SentAt string `json:"sentAt"`
	Data   string `json:"data,omitempty"`
}

func screenDir() string {
	d := filepath.Join(configDir(), "screen")
	os.MkdirAll(d, 0o755)
	return d
}

func saveScreen(meta ScreenMeta, frames, delay int) error {
	raw, err := base64.StdEncoding.DecodeString(meta.Data)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return os.ErrInvalid
	}
	if err := os.WriteFile(filepath.Join(screenDir(), "current.bin"), raw, 0o644); err != nil {
		return err
	}
	info := ScreenInfo{Name: safeName(meta.Name), Type: meta.Type, Fit: meta.Fit, Step: max(meta.Step, 1), Frames: frames, Delay: delay,
		SentAt: time.Now().Format(time.RFC3339)}
	b, _ := json.MarshalIndent(info, "", "  ")
	return os.WriteFile(filepath.Join(screenDir(), "screen.json"), b, 0o644)
}

func loadScreen(withData bool) *ScreenInfo {
	b, err := os.ReadFile(filepath.Join(screenDir(), "screen.json"))
	if err != nil {
		return nil
	}
	var info ScreenInfo
	if json.Unmarshal(b, &info) != nil {
		return nil
	}
	if withData {
		raw, err := os.ReadFile(filepath.Join(screenDir(), "current.bin"))
		if err != nil {
			return nil
		}
		info.Data = base64.StdEncoding.EncodeToString(raw)
	}
	return &info
}

// safeName keeps letters, digits, spaces and . _ - only.
func safeName(n string) string {
	n = filepath.Base(n)
	var b strings.Builder
	for _, r := range n {
		switch {
		case r == ' ' || r == '.' || r == '_' || r == '-',
			r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r > 127:
			b.WriteRune(r)
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" && s != "." {
		return s
	}
	return "ecran-m87.gif"
}

// exportScreen shows a Save As dialog and copies the stored image. Returns "" if cancelled.
func exportScreen(owner uintptr) (string, error) {
	info := loadScreen(false)
	if info == nil {
		return "", os.ErrNotExist
	}
	raw, err := os.ReadFile(filepath.Join(screenDir(), "current.bin"))
	if err != nil {
		return "", err
	}
	ext := strings.ToLower(filepath.Ext(info.Name))
	if ext == "" {
		ext = ".gif"
	}
	file := make([]uint16, 1024)
	copy(file, syscall.StringToUTF16(info.Name))
	filter := syscall.StringToUTF16("Image (*" + ext + ")\x00*" + ext + "\x00" + tr("export.all") + " (*.*)\x00*.*\x00")
	defExt := syscall.StringToUTF16(strings.TrimPrefix(ext, "."))
	title := syscall.StringToUTF16(tr("export.title"))
	ofn := win.OPENFILENAME{
		HwndOwner:   win.HWND(owner),
		LpstrFilter: &filter[0],
		LpstrFile:   &file[0],
		NMaxFile:    uint32(len(file)),
		LpstrTitle:  &title[0],
		LpstrDefExt: &defExt[0],
		Flags:       win.OFN_OVERWRITEPROMPT | win.OFN_PATHMUSTEXIST | win.OFN_NOCHANGEDIR,
	}
	ofn.LStructSize = uint32(unsafe.Sizeof(ofn))
	if !win.GetSaveFileName(&ofn) {
		return "", nil
	}
	path := syscall.UTF16ToString(file)
	return path, os.WriteFile(path, raw, 0o644)
}
