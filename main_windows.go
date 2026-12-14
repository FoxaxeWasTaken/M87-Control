//go:build windows

package main

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"golang.org/x/sys/windows"
)

const appVersion = "1.6.2"
const appTitle = "M87 Control"

//go:embed ui.html
var uiHTML string

type App struct {
	mw                        *walk.MainWindow // fenêtre invisible qui porte l'icône de notification
	ni                        *walk.NotifyIcon
	actStatus, actLast        *walk.Action
	actSync, actOpen, actQuit *walk.Action
	iconOK, iconOff           *walk.Icon
	resetTimer                chan struct{}
	screenMu                  sync.Mutex  // un envoi heure/volume à la fois
	uploading, cancelUpload   atomic.Bool // envoi d'image en cours / annulation demandée

	wvMu      sync.Mutex
	wv        webview2.WebView
	wvOpening bool

	mu         sync.Mutex // protège les champs ci-dessous
	cfg        Config
	conn       Connection
	lastSync   time.Time // dernier envoi réussi (heure + volume)
	lastVol    int       // dernier volume envoyé avec succès
	lastVolTry int       // dernier volume tenté (évite de réessayer en boucle)
	liveVol    int       // volume Windows actuel (affichage instantané dans la fenêtre)
	lastErr    error
	syncing    bool
	btWorks    bool
}

// UIState : état envoyé à l'interface.
type UIState struct {
	Conn          string `json:"conn"`
	ConnLabel     string `json:"connLabel"`
	LastSync      string `json:"lastSync"`
	LastError     string `json:"lastError"`
	Interval      int    `json:"interval"`
	VolumeMode    int    `json:"volumeMode"`
	Volume        int    `json:"volume"`
	SyncOnConnect bool   `json:"syncOnConnect"`
	AutoClock     bool   `json:"autoClock"`
	VolumeOn      bool   `json:"volumeOn"`
	Autostart     bool   `json:"autostart"`
	Notifications bool   `json:"notifications"`
	Syncing       bool   `json:"syncing"`
	BTWorks       bool   `json:"btWorks"`
	Language      string `json:"language"`
	Version       string `json:"version"`
	MsPerChunk    int    `json:"msPerChunk"` // vitesse mesurée lors du dernier envoi d'image
}

func main() {
	// Instance unique : si l'appli tourne déjà, on lui demande d'ouvrir sa fenêtre.
	showEvt, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(`Local\M87Control.Show`))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.SetEvent(showEvt)
		return
	}

	startHidden := false
	for _, a := range os.Args[1:] {
		if a == "--tray" {
			startHidden = true
		}
	}

	app := &App{cfg: loadConfig(), resetTimer: make(chan struct{}, 1), lastVol: -1, lastVolTry: -1, liveVol: -1}
	setLang(app.cfg.Language)
	goodLink = app.cfg.LastLink // évite de réessayer les mauvaises interfaces à chaque démarrage
	onGoodLink = func(id string) { app.updateConfig(func(c *Config) { c.LastLink = id }) }
	logf("démarrage v%s (caché=%v)", appVersion, startHidden)
	if autostartEnabled() {
		setAutostart(true) // met à jour le chemin de l'exe et retire l'ancienne entrée
	}
	if err := app.buildTray(); err != nil {
		walk.MsgBox(nil, appTitle, tr("startup.fail", err), walk.MsgBoxIconError)
		return
	}

	go app.waitShowEvent(showEvt)
	go func() {
		app.setConn(detectNow())
		app.sendScreen("auto")
		go app.watchLoop()
		go app.volumeLoop()
		go app.liveVolumeLoop()
		app.clockLoop()
	}()
	if !startHidden {
		app.openSettings()
	}

	app.mw.Run()
	app.ni.Dispose()
}

// ------------------------------------------------------------------ zone de notification

func (a *App) buildTray() error {
	a.iconOK, _ = walk.NewIconFromResourceId(2)
	a.iconOff, _ = walk.NewIconFromResourceId(3)
	if a.iconOK == nil {
		a.iconOK = walk.IconApplication()
	}
	if a.iconOff == nil {
		a.iconOff = a.iconOK
	}
	if err := (MainWindow{AssignTo: &a.mw, Title: appTitle + " (tray)", Visible: false, Layout: VBox{}}).Create(); err != nil {
		return err
	}
	var err error
	if a.ni, err = walk.NewNotifyIcon(a.mw); err != nil {
		return err
	}
	a.ni.SetIcon(a.iconOff)
	a.ni.SetToolTip(appTitle)
	a.ni.MouseDown().Attach(func(_, _ int, b walk.MouseButton) {
		if b == walk.LeftButton {
			a.openSettings()
		}
	})
	a.ni.MessageClicked().Attach(a.openSettings)

	menu := a.ni.ContextMenu().Actions()
	a.actStatus = disabledAction("")
	a.actLast = disabledAction("")
	a.actSync = action("", func() { go a.sendScreen("manual") })
	a.actOpen = action("", a.openSettings)
	a.actQuit = action("", a.quit)
	menu.Add(a.actStatus)
	menu.Add(a.actLast)
	menu.Add(walk.NewSeparatorAction())
	menu.Add(a.actSync)
	menu.Add(a.actOpen)
	menu.Add(walk.NewSeparatorAction())
	menu.Add(a.actQuit)
	a.retextTray()
	return a.ni.SetVisible(true)
}

func action(text string, fn func()) *walk.Action {
	act := walk.NewAction()
	act.SetText(text)
	act.Triggered().Attach(fn)
	return act
}

func disabledAction(text string) *walk.Action {
	act := walk.NewAction()
	act.SetText(text)
	act.SetEnabled(false)
	return act
}

func (a *App) retextTray() {
	s := a.uiState()
	last := s.LastSync
	if last == "" {
		last = tr("tray.never")
	}
	a.actStatus.SetText(tr("tray.status", s.ConnLabel))
	a.actLast.SetText(tr("tray.last", last))
	a.actSync.SetText(tr("tray.sync"))
	a.actOpen.SetText(tr("tray.open"))
	a.actQuit.SetText(tr("tray.quit"))
	if (s.Conn == "cable" || s.Conn == "dongle") && s.LastError == "" {
		a.ni.SetIcon(a.iconOK)
	} else {
		a.ni.SetIcon(a.iconOff)
	}
	tip := appTitle + "\n" + s.ConnLabel
	a.mu.Lock()
	if !a.lastSync.IsZero() {
		tip += tr("tray.tipAt", a.lastSync.Format("15:04"))
	}
	a.mu.Unlock()
	a.ni.SetToolTip(tip)
}

func (a *App) quit() {
	logf("arrêt demandé")
	a.wvMu.Lock()
	if a.wv != nil {
		a.wv.Destroy()
	}
	a.wvMu.Unlock()
	a.ni.SetVisible(false)
	walk.App().Exit(0)
}

// ------------------------------------------------------------------ fenêtre de réglages (WebView2)

var (
	modUser32                = windows.NewLazySystemDLL("user32.dll")
	procShowWindow           = modUser32.NewProc("ShowWindow")
	procSetForegroundWindow  = modUser32.NewProc("SetForegroundWindow")
	procGetDpiForWindow      = modUser32.NewProc("GetDpiForWindow")
	procGetDpiForSystem      = modUser32.NewProc("GetDpiForSystem")
	procSetWindowPos         = modUser32.NewProc("SetWindowPos")
	procGetSystemMetrics     = modUser32.NewProc("GetSystemMetrics")
	procSystemParametersInfo = modUser32.NewProc("SystemParametersInfoW")
	modDwm                   = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttr     = modDwm.NewProc("DwmSetWindowAttribute")
)

func foreground(hwnd uintptr) {
	procShowWindow.Call(hwnd, 9) // SW_RESTORE
	procSetForegroundWindow.Call(hwnd)
}

func systemScale() float64 {
	if procGetDpiForSystem.Find() == nil {
		if d, _, _ := procGetDpiForSystem.Call(); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

// styleWindow : barre de titre noire (Windows 10/11) et taille adaptée à l'échelle de l'écran.
func styleWindow(hwnd uintptr, w, h int) {
	if procDwmSetWindowAttr.Find() == nil {
		on := int32(1)
		procDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4) // mode sombre
		caption := uint32(0x000B0A0A)                                        // #0A0A0B (COLORREF = 0x00BBGGRR)
		procDwmSetWindowAttr.Call(hwnd, 35, uintptr(unsafe.Pointer(&caption)), 4)
		text := uint32(0x00F5F4F4)
		procDwmSetWindowAttr.Call(hwnd, 36, uintptr(unsafe.Pointer(&text)), 4)
		border := uint32(0x0037AFD4) // doré
		procDwmSetWindowAttr.Call(hwnd, 34, uintptr(unsafe.Pointer(&border)), 4)
	}
	scale := systemScale()
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d > 0 {
			scale = float64(d) / 96
		}
	}
	pw, ph := int(float64(w)*scale), int(float64(h)*scale)
	// Zone utile de l'écran (sans la barre des tâches) : la fenêtre doit y tenir.
	var wa struct{ L, T, R, B int32 }
	procSystemParametersInfo.Call(0x30, 0, uintptr(unsafe.Pointer(&wa)), 0) // SPI_GETWORKAREA
	if wa.R <= wa.L {
		sw, _, _ := procGetSystemMetrics.Call(0)
		sh, _, _ := procGetSystemMetrics.Call(1)
		wa.R, wa.B = int32(sw), int32(sh)
	}
	ww, wh := int(wa.R-wa.L), int(wa.B-wa.T)
	ph = min(ph, wh-int(16*scale))
	x, y := int(wa.L)+(ww-pw)/2, int(wa.T)+(wh-ph)/2
	procSetWindowPos.Call(hwnd, 0, uintptr(max(x, 0)), uintptr(max(y, 0)), uintptr(pw), uintptr(ph), 0x0004|0x0010) // NOZORDER|NOACTIVATE
}

func (a *App) openSettings() {
	a.wvMu.Lock()
	if a.wv != nil {
		hwnd := uintptr(a.wv.Window())
		a.wvMu.Unlock()
		foreground(hwnd)
		return
	}
	if a.wvOpening {
		a.wvMu.Unlock()
		return
	}
	a.wvOpening = true
	a.wvMu.Unlock()

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// WebView2 exige un fil COM "STA" ; la bibliothèque ne l'initialise que sur le fil principal.
		if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
			defer windows.CoUninitialize()
		}
		defer func() {
			a.wvMu.Lock()
			a.wv, a.wvOpening = nil, false
			a.wvMu.Unlock()
		}()

		os.Setenv("WEBVIEW2_DEFAULT_BACKGROUND_COLOR", "FF0A0A0B") // pas de flash blanc à l'ouverture
		const w, h = 600, 800
		wv := webview2.NewWithOptions(webview2.WebViewOptions{
			AutoFocus: true,
			DataPath:  filepath.Join(configDir(), "WebView2"),
			WindowOptions: webview2.WindowOptions{
				Title: appTitle, Width: w, Height: h, IconId: 2, Center: true,
			},
		})
		if wv == nil {
			logf("WebView2 indisponible")
			a.mw.Synchronize(func() { walk.MsgBox(nil, appTitle, tr("webview.miss"), walk.MsgBoxIconError) })
			return
		}
		wv.SetSize(w, h, webview2.HintFixed)
		styleWindow(uintptr(wv.Window()), w, h)
		a.bind(wv)
		wv.SetHtml(uiHTML)

		a.wvMu.Lock()
		a.wv = wv
		a.wvMu.Unlock()
		foreground(uintptr(wv.Window()))
		wv.Run()
	}()
}

// eval exécute du JavaScript dans la fenêtre si elle est ouverte.
func (a *App) eval(js string) {
	a.wvMu.Lock()
	wv := a.wv
	a.wvMu.Unlock()
	if wv != nil {
		wv.Dispatch(func() { wv.Eval(js) })
	}
}

func (a *App) windowOpen() bool {
	a.wvMu.Lock()
	defer a.wvMu.Unlock()
	return a.wv != nil
}

func jsCall(fn string, args ...any) string {
	s := "window.app && app." + fn + "("
	for i, v := range args {
		b, _ := json.Marshal(v)
		if i > 0 {
			s += ","
		}
		s += string(b)
	}
	return s + ")"
}

type kbResult struct {
	OK    bool      `json:"ok"`
	Data  *Lighting `json:"data,omitempty"`
	Error string    `json:"error,omitempty"`
}

// withDeadline exécute fn en arrière-plan et abandonne l'attente au bout de d.
func withDeadline(d time.Duration, fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		return errNoReply
	}
}

// bind expose les fonctions Go à l'interface. Elles rendent la main tout de suite :
// les échanges avec le clavier se font en arrière-plan et le résultat est poussé ensuite.
func (a *App) bind(wv webview2.WebView) {
	wv.Bind("getState", func() UIState { return a.uiState() })

	wv.Bind("setIntervalMinutes", func(m int) {
		if m <= 0 || m > maxIntervalMinutes {
			return
		}
		a.updateConfig(func(c *Config) { c.IntervalMinutes = m })
		select {
		case a.resetTimer <- struct{}{}:
		default:
		}
	})

	wv.Bind("setVolumeMode", func(m int) {
		if m == 0 || m < -1 || m > maxIntervalMinutes {
			return
		}
		a.updateConfig(func(c *Config) { c.VolumeMode = m })
		a.mu.Lock()
		a.lastVolTry = -1
		a.mu.Unlock()
		go a.refresh()
	})

	wv.Bind("setLanguage", func(l string) {
		setLang(l)
		a.updateConfig(func(c *Config) { c.Language = lang() })
		a.refresh()
	})

	wv.Bind("setOption", func(name string, on bool) error {
		switch name {
		case "autostart":
			if err := setAutostart(on); err != nil {
				return errors.New(tr("err.autostart", err))
			}
		case "syncOnConnect":
			a.updateConfig(func(c *Config) { c.SyncOnConnect = on })
		case "notifications":
			a.updateConfig(func(c *Config) { c.Notifications = on })
		case "autoClock":
			a.updateConfig(func(c *Config) { c.AutoClock = on })
			go a.refresh()
		case "volumeOn":
			a.updateConfig(func(c *Config) { c.VolumeOn = &on })
			a.mu.Lock()
			a.lastVolTry = -1
			a.mu.Unlock()
			go a.refresh()
		}
		return nil
	})

	wv.Bind("syncNow", func() { go a.sendScreen("manual") })

	wv.Bind("readKeyboard", func() {
		go func() {
			var l Lighting
			err := withDeadline(10*time.Second, func() error {
				var err error
				l, _, err = readLighting()
				return err
			})
			res := kbResult{OK: err == nil}
			if err == nil {
				res.Data = &l
			} else {
				res.Error = err.Error()
				logf("lecture réglages : %v", err)
			}
			a.eval(jsCall("keyboard", res))
		}()
	})

	wv.Bind("applyKeyboard", func(l Lighting) {
		go func() {
			err := withDeadline(15*time.Second, func() error {
				_, err := applyLighting(l)
				return err
			})
			res := kbResult{OK: err == nil}
			if err != nil {
				res.Error = capitalize(err.Error())
				logf("application réglages : %v", err)
			}
			a.eval(jsCall("applied", res))
		}()
	})

	// Image / GIF : l'interface décode et redimensionne, Go envoie les images RGB565.
	wv.Bind("uploadScreen", func(frames []string, delayMs int, meta ScreenMeta) {
		if !a.uploading.CompareAndSwap(false, true) {
			return
		}
		a.cancelUpload.Store(false)
		go func() {
			defer a.uploading.Store(false)
			if len(frames) > screenMaxFrames {
				frames = frames[:screenMaxFrames] // limite avant tout décodage
			}
			if len(meta.Data) > 96<<20 { // fichier d'origine > ~70 Mo : on ne le mémorise pas
				meta.Data = ""
			}
			raw := make([][]byte, 0, len(frames))
			for _, f := range frames {
				b, err := base64.StdEncoding.DecodeString(f)
				if err != nil || len(b) != screenFrameSize {
					a.eval(jsCall("uploaded", kbResult{Error: capitalize(errRejected.Error())}))
					return
				}
				raw = append(raw, b)
			}
			if delayMs < 20 {
				delayMs = 100
			}
			lastPush := time.Time{}
			ms, err := uploadScreen(raw, delayMs, func(done, total int) {
				if done == total || time.Since(lastPush) > 150*time.Millisecond {
					lastPush = time.Now()
					a.eval(jsCall("uploadProgress", done, total))
				}
			}, a.cancelUpload.Load)
			res := kbResult{OK: err == nil}
			if err == nil {
				if e := saveScreen(meta, len(raw), delayMs); e != nil {
					logf("mémorisation de l'image : %v", e)
				}
				if ms > 0 {
					a.updateConfig(func(c *Config) { c.ScreenMsPerChunk = ms }) // pour estimer les prochains envois
				}
			}
			if err != nil {
				res.Error = capitalize(err.Error())
				logf("envoi écran : %v", err)
				a.uploading.Store(false)
				go a.sendScreen("auto") // remet l'heure après un abandon, comme le logiciel de référence
			}
			a.eval(jsCall("uploaded", res))
		}()
	})

	wv.Bind("cancelUpload", func() { a.cancelUpload.Store(true) })

	// Image actuellement sur l'écran (dernier envoi réussi), avec le fichier d'origine.
	wv.Bind("getScreen", func() *ScreenInfo { return loadScreen(true) })

	wv.Bind("exportScreen", func() {
		path, err := exportScreen(uintptr(wv.Window()))
		switch {
		case err != nil && os.IsNotExist(err):
			a.eval(jsCall("toast", tr("export.none"), true))
		case err != nil:
			a.eval(jsCall("toast", err.Error(), true))
		case path != "":
			a.eval(jsCall("toast", tr("export.done", filepath.Base(path)), false))
		}
	})

	// Profil brut (hexa) : sert à repérer les octets de réglages non documentés en comparant deux lectures.
	wv.Bind("copyProfile", func() {
		go func() {
			p, conn, err := readRawProfile()
			if err != nil {
				a.eval(jsCall("toast", capitalize(err.Error()), true))
				return
			}
			text := fmt.Sprintf("M87 profile (%s, %s, %s)\n%s", conn.Key(), appVersion, time.Now().Format("2006-01-02 15:04:05"), hexDump(p))
			a.mw.Synchronize(func() {
				if walk.Clipboard().SetText(text) == nil {
					a.eval(jsCall("toast", tr("toast.profile"), false))
				}
			})
		}()
	})

	wv.Bind("copyDiagnostic", func() {
		go func() {
			text := diagnostic()
			a.mu.Lock()
			if a.lastErr != nil {
				text += "\nlast error: " + a.lastErr.Error() + "\n"
			}
			a.mu.Unlock()
			a.mw.Synchronize(func() {
				if walk.Clipboard().SetText(text) == nil {
					a.eval(jsCall("toast", tr("toast.diag"), false))
				}
			})
		}()
	})
}

func (a *App) updateConfig(fn func(c *Config)) {
	a.mu.Lock()
	fn(&a.cfg)
	cfg := a.cfg
	a.mu.Unlock()
	saveConfig(cfg)
}

// ------------------------------------------------------------------ boucles

func (a *App) interval() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Duration(a.cfg.IntervalMinutes) * time.Minute
}

// clockLoop : resynchronisation périodique de l'heure.
func (a *App) clockLoop() {
	t := time.NewTimer(a.interval())
	for {
		select {
		case <-t.C:
			a.mu.Lock()
			on := a.cfg.AutoClock
			a.mu.Unlock()
			if on {
				a.sendScreen("auto")
			}
		case <-a.resetTimer:
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
		}
		t.Reset(a.interval())
	}
}

// volumeLoop : met à jour le volume affiché (en direct ou à intervalle).
// L'heure et le volume partent dans le même message, donc chaque envoi remet aussi l'heure.
//
// En direct, on n'envoie qu'une fois le volume stable : chaque message occupe le clavier un
// instant, et envoyer à chaque cran de la molette lui faisait rater des frappes.
func (a *App) volumeLoop() {
	const settle = 1500 * time.Millisecond // le volume doit être stable depuis ce délai
	const minGap = 3 * time.Second         // écart minimal entre deux envois
	pending, pendingSince := -1, time.Time{}
	for {
		time.Sleep(500 * time.Millisecond)
		a.mu.Lock()
		mode, conn, lastVol, lastTry, last := a.cfg.VolumeMode, a.conn, a.lastVol, a.lastVolTry, a.lastSync
		if a.cfg.VolumeOn != nil && !*a.cfg.VolumeOn {
			mode = 0
		}
		a.mu.Unlock()
		if mode == 0 || !conn.CanSend() {
			pending = -1
			continue
		}
		if mode == -1 {
			vol, ok := systemVolume()
			if !ok || vol == lastVol || vol == lastTry {
				pending = -1
				continue
			}
			if vol != pending {
				pending, pendingSince = vol, time.Now()
				continue
			}
			if time.Since(pendingSince) >= settle && time.Since(last) >= minGap {
				a.sendScreen("volume")
				pending = -1
			}
			continue
		}
		if time.Since(last) >= time.Duration(mode)*time.Minute {
			a.sendScreen("volume")
		}
	}
}

// shownVolume : volume à afficher (a.mu verrouillé). En direct, le volume Windows actuel,
// sinon le dernier volume réellement envoyé au clavier.
func (a *App) shownVolume() int {
	if a.cfg.VolumeMode == -1 && a.liveVol >= 0 {
		return a.liveVol
	}
	return a.lastVol
}

// liveVolumeLoop : met à jour le volume dans la fenêtre dès qu'il change (lecture toutes les 150 ms).
// Le clavier, lui, reçoit le volume via volumeLoop une fois la molette relâchée.
func (a *App) liveVolumeLoop() {
	for {
		time.Sleep(150 * time.Millisecond)
		if !a.windowOpen() {
			continue
		}
		vol, ok := systemVolume()
		if !ok {
			continue
		}
		a.mu.Lock()
		changed := vol != a.liveVol
		a.liveVol = vol
		show := a.shownVolume()
		a.mu.Unlock()
		if changed {
			a.eval(jsCall("volume", show))
		}
	}
}

// watchLoop surveille le branchement du clavier.
func (a *App) watchLoop() {
	a.mu.Lock()
	prev := a.conn
	a.mu.Unlock()
	for {
		time.Sleep(3 * time.Second)
		c := detectNow()
		if c == prev {
			continue
		}
		logf("connexion : %s -> %s", prev.Key(), c.Key())
		a.setConn(c)
		a.mu.Lock()
		onConnect := a.cfg.SyncOnConnect
		a.mu.Unlock()
		if c.CanSend() && !prev.CanSend() && onConnect {
			time.Sleep(1500 * time.Millisecond) // laisse le clavier finir de s'initialiser
			a.sendScreen("connect")
		}
		prev = c
	}
}

func (a *App) waitShowEvent(h windows.Handle) {
	for {
		if ev, _ := windows.WaitForSingleObject(h, windows.INFINITE); ev == windows.WAIT_OBJECT_0 {
			a.mw.Synchronize(a.openSettings)
		}
	}
}

func (a *App) setConn(c Connection) {
	a.mu.Lock()
	if c != a.conn {
		a.lastErr = nil
		a.lastVolTry = -1
	}
	a.conn = c
	a.mu.Unlock()
	a.refresh()
}

// sendScreen envoie l'heure et le volume. kind : "manual", "auto", "connect" ou "volume".
func (a *App) sendScreen(kind string) {
	if a.uploading.Load() {
		return // l'écran reçoit une image : on ne l'interrompt pas
	}
	a.screenMu.Lock()
	defer a.screenMu.Unlock()

	if kind != "volume" {
		a.mu.Lock()
		a.syncing = true
		a.mu.Unlock()
		a.refresh()
		// Envoi pile au changement de seconde pour un affichage le plus juste possible.
		now := time.Now()
		time.Sleep(now.Truncate(time.Second).Add(time.Second).Sub(now))
	}

	vol, ok := systemVolume()
	if !ok {
		vol = 50
	}
	conn, err := syncScreen(time.Now(), vol)

	a.mu.Lock()
	prevErr := a.lastErr
	a.conn = conn
	a.lastVolTry = vol
	a.syncing = false
	if err == nil {
		a.lastSync = time.Now()
		a.lastVol = vol
		a.lastErr = nil
		if conn == ConnBluetooth {
			a.btWorks = true
		}
	} else if kind != "volume" || conn.CanSend() {
		a.lastErr = err
	}
	notify := a.cfg.Notifications
	a.mu.Unlock()

	if err != nil && (prevErr == nil || prevErr.Error() != err.Error()) {
		logf("envoi %s échoué (%s) : %v", kind, conn.Key(), err)
	}
	if err == nil && kind != "volume" {
		logf("heure envoyée (%s, %s, volume %d)", kind, conn.Key(), vol)
	}
	a.refresh()

	switch {
	case kind == "manual" && a.windowOpen():
		if err == nil {
			a.eval(jsCall("toast", tr("toast.synced", conn.String()), false))
		} else {
			a.eval(jsCall("toast", capitalize(err.Error()), true))
		}
		a.eval(jsCall("synced"))
	case kind == "manual":
		a.mw.Synchronize(func() {
			if err == nil {
				a.ni.ShowInfo(appTitle, tr("notif.synced", conn.String()))
			} else {
				a.ni.ShowWarning(appTitle, capitalize(err.Error())+".")
			}
		})
	case kind == "auto" && err != nil && conn.CanSend() && notify && (prevErr == nil || prevErr.Error() != err.Error()):
		a.mw.Synchronize(func() { a.ni.ShowWarning(appTitle, capitalize(err.Error())+".") })
	}
}

func (a *App) uiState() UIState {
	autostart := autostartEnabled()
	a.mu.Lock()
	defer a.mu.Unlock()
	s := UIState{
		Conn:          a.conn.Key(),
		ConnLabel:     a.conn.String(),
		Interval:      a.cfg.IntervalMinutes,
		VolumeMode:    a.cfg.VolumeMode,
		Volume:        a.shownVolume(),
		SyncOnConnect: a.cfg.SyncOnConnect,
		AutoClock:     a.cfg.AutoClock,
		VolumeOn:      a.cfg.VolumeOn == nil || *a.cfg.VolumeOn,
		Notifications: a.cfg.Notifications,
		Autostart:     autostart,
		Syncing:       a.syncing,
		BTWorks:       a.btWorks,
		Language:      lang(),
		Version:       appVersion,
		MsPerChunk:    a.cfg.ScreenMsPerChunk,
	}
	if !a.lastSync.IsZero() {
		s.LastSync = formatWhen(a.lastSync)
	}
	if a.lastErr != nil && !errors.Is(a.lastErr, errNotFound) && !errors.Is(a.lastErr, errDongleOff) && !errors.Is(a.lastErr, errBluetooth) {
		s.LastError = capitalize(a.lastErr.Error()) + "."
	}
	return s
}

// refresh met à jour l'icône, son menu et la fenêtre si elle est ouverte.
func (a *App) refresh() {
	a.eval(jsCall("state", a.uiState()))
	a.mw.Synchronize(a.retextTray)
}

func formatWhen(t time.Time) string {
	now := time.Now()
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return tr("when.today", t.Format("15:04:05"))
	}
	return tr("when.date", t.Format("02/01"), t.Format("15:04"))
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) > 0 && r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}
