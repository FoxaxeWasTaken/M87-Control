//go:build windows

package main

// Mémoire de l'image envoyée à l'écran du clavier (le clavier ne permet pas de la relire)
// et export vers un fichier choisi par l'utilisateur.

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

// ScreenMeta : fichier d'origine transmis par l'interface avec les images à envoyer.
type ScreenMeta struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Fit  string `json:"fit"`
	Step int    `json:"step"` // 1 = toutes les images, 2 = une sur deux…
	Data string `json:"data"` // fichier d'origine en base64
}

// ScreenInfo : image actuellement sur l'écran (dernier envoi réussi depuis M87 Control).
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

// safeName garde un nom de fichier propre (lettres, chiffres, espaces, . _ -).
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

// exportScreen ouvre « Enregistrer sous » (fenêtre parente : owner) et copie l'image de l'écran.
// Renvoie le chemin choisi, "" si l'utilisateur a annulé.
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
		return "", nil // annulé
	}
	path := syscall.UTF16ToString(file)
	return path, os.WriteFile(path, raw, 0o644)
}
