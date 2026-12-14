//go:build windows

package main

// Volume système (Core Audio), configuration, démarrage automatique et journal.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// ------------------------------------------------------------------ volume

var (
	modOle32             = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
)

func comCall(obj uintptr, index int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

// systemVolume renvoie le volume principal de Windows (0-100, 0 si muet).
func systemVolume() (int, bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err == nil {
		defer windows.CoUninitialize()
	}

	clsid, _ := windows.GUIDFromString("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidEnum, _ := windows.GUIDFromString("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	iidVol, _ := windows.GUIDFromString("{5CDF2C82-841E-4546-9722-0CF74078229A}")
	const clsctxAll = 0x17

	var enum uintptr
	if r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsid)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidEnum)), uintptr(unsafe.Pointer(&enum))); r != 0 || enum == 0 {
		return 0, false
	}
	defer comRelease(enum)

	var dev uintptr // GetDefaultAudioEndpoint(eRender, eMultimedia)
	if comCall(enum, 4, 0, 1, uintptr(unsafe.Pointer(&dev))) != 0 || dev == 0 {
		return 0, false
	}
	defer comRelease(dev)

	var vol uintptr // IMMDevice::Activate
	if comCall(dev, 3, uintptr(unsafe.Pointer(&iidVol)), clsctxAll, 0, uintptr(unsafe.Pointer(&vol))) != 0 || vol == 0 {
		return 0, false
	}
	defer comRelease(vol)

	var mute int32
	if comCall(vol, 15, uintptr(unsafe.Pointer(&mute))) == 0 && mute != 0 {
		return 0, true
	}
	var level float32 // GetMasterVolumeLevelScalar
	if comCall(vol, 9, uintptr(unsafe.Pointer(&level))) != 0 {
		return 0, false
	}
	return int(level*100 + 0.5), true
}

// ------------------------------------------------------------------ config

type Config struct {
	IntervalMinutes  int    `json:"interval_minutes"` // heure : fréquence de resynchronisation
	AutoClock        bool   `json:"auto_clock"`       // remise à l'heure automatique activée
	VolumeMode       int    `json:"volume_mode"`      // volume : -1 en direct, sinon minutes
	VolumeOn         *bool  `json:"volume_on"`        // affichage du volume activé (nil = ancienne config)
	SyncOnConnect    bool   `json:"sync_on_connect"`
	Notifications    bool   `json:"notifications"`
	Language         string `json:"language"`            // "fr" ou "en"
	ScreenMsPerChunk int    `json:"screen_ms_per_chunk"` // vitesse mesurée du dernier envoi d'image
	LastLink         string `json:"last_link"`           // interface HID qui a fonctionné en dernier
}

const maxIntervalMinutes = 7 * 24 * 60 // durée personnalisée : jusqu'à 7 jours

func defaultConfig() Config {
	return Config{IntervalMinutes: 180, VolumeMode: -1, SyncOnConnect: true, Notifications: true, Language: "fr", AutoClock: true}
}

func configDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = os.TempDir()
	}
	d = filepath.Join(d, "M87 Control")
	os.MkdirAll(d, 0o755)
	return d
}

func loadConfig() Config {
	c := defaultConfig()
	data, err := os.ReadFile(filepath.Join(configDir(), "config.json"))
	if err == nil {
		json.Unmarshal(data, &c)
	}
	if c.IntervalMinutes <= 0 {
		c.IntervalMinutes = 180
	}
	if c.VolumeOn == nil { // config d'avant la 1.6.1 : « désactivé » était le mode 0
		on := c.VolumeMode != 0
		c.VolumeOn = &on
	}
	if c.VolumeMode == 0 || c.VolumeMode < -1 || c.VolumeMode > maxIntervalMinutes {
		c.VolumeMode = -1
	}
	if c.IntervalMinutes > maxIntervalMinutes {
		c.IntervalMinutes = maxIntervalMinutes
	}
	if c.Language != "en" {
		c.Language = "fr"
	}
	return c
}

func saveConfig(c Config) {
	data, _ := json.MarshalIndent(c, "", "  ")
	os.WriteFile(filepath.Join(configDir(), "config.json"), data, 0o644)
}

// ------------------------------------------------------------------ démarrage auto

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "M87 Control"
const oldRunValue = "RK Clock Sync" // ancienne version

func autostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}

func setAutostart(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		err = k.DeleteValue(runValue)
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	k.DeleteValue(oldRunValue)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(runValue, fmt.Sprintf(`"%s" --tray`, exe))
}

// ------------------------------------------------------------------ journal

var logMu sync.Mutex

func logf(format string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	p := filepath.Join(configDir(), "journal.txt")
	if st, err := os.Stat(p); err == nil && st.Size() > 512*1024 {
		os.Rename(p, p+".old")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
}
