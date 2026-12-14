package main

// Textes côté Go (menu de l'icône, notifications, erreurs). L'interface a son propre dictionnaire dans ui.html.

import (
	"fmt"
	"sync/atomic"
)

var curLang atomic.Value // "fr" ou "en"

func setLang(l string) {
	if l != "en" {
		l = "fr"
	}
	curLang.Store(l)
}

func lang() string {
	if v, ok := curLang.Load().(string); ok {
		return v
	}
	return "fr"
}

var texts = map[string][2]string{ // {fr, en}
	"conn.cable":     {"Câble USB", "USB cable"},
	"conn.dongle":    {"Dongle 2.4 GHz", "2.4 GHz dongle"},
	"conn.dongleOff": {"Dongle · clavier éteint", "Dongle · keyboard off"},
	"conn.bluetooth": {"Bluetooth", "Bluetooth"},
	"conn.none":      {"Non détecté", "Not detected"},

	"err.notFound":  {"clavier M87 non détecté", "M87 keyboard not detected"},
	"err.dongleOff": {"le dongle est branché mais le clavier est éteint ou en veille", "the dongle is plugged in but the keyboard is off or asleep"},
	"err.bluetooth": {"en Bluetooth, le clavier n'accepte aucune commande : utilise le câble USB ou le dongle", "over Bluetooth the keyboard accepts no commands: use the USB cable or the dongle"},
	"err.rejected":  {"le clavier a été détecté mais n'a pas accepté la commande (le logiciel RK officiel est-il ouvert ?)", "the keyboard was found but rejected the command (is the official RK software running?)"},
	"err.noReply":   {"le clavier n'a pas répondu (il est peut-être en veille : appuie sur une touche et réessaie)", "the keyboard did not answer (it may be asleep: press a key and try again)"},
	"err.busy":      {"le clavier est occupé, réessaie dans un instant", "the keyboard is busy, try again in a moment"},
	"err.enum":      {"impossible de lister les périphériques USB", "unable to list USB devices"},
	"err.cableOnly": {"l'envoi d'image n'est possible qu'en câble USB", "images can only be sent over the USB cable"},
	"err.cancelled": {"envoi annulé", "upload cancelled"},
	"err.screenAck": {"l'écran du clavier n'a pas confirmé la réception, envoi interrompu", "the keyboard screen did not acknowledge the data, upload stopped"},
	"export.title":  {"Exporter l'image de l'écran", "Export the screen image"},
	"export.all":    {"Tous les fichiers", "All files"},
	"export.done":   {"Image exportée : %s", "Image exported: %s"},
	"export.none":   {"Aucune image envoyée depuis M87 Control pour l'instant", "No image sent from M87 Control yet"},
	"err.autostart": {"impossible de modifier le démarrage automatique : %v", "unable to change startup setting: %v"},

	"tray.status": {"Clavier : %s", "Keyboard: %s"},
	"tray.last":   {"Dernière synchro : %s", "Last sync: %s"},
	"tray.never":  {"jamais", "never"},
	"tray.sync":   {"Synchroniser l'heure", "Sync clock now"},
	"tray.open":   {"Ouvrir M87 Control", "Open M87 Control"},
	"tray.quit":   {"Quitter", "Quit"},
	"tray.tipAt":  {" · heure envoyée à %s", " · clock sent at %s"},

	"when.today": {"aujourd'hui à %s", "today at %s"},
	"when.date":  {"le %s à %s", "on %s at %s"},

	"notif.synced": {"Heure envoyée au clavier (%s).", "Clock sent to the keyboard (%s)."},
	"toast.synced": {"Heure envoyée au clavier (%s)", "Clock sent to the keyboard (%s)"},
	"toast.diag":   {"Diagnostic copié dans le presse-papiers", "Diagnostics copied to the clipboard"},
	"webview.miss": {"Le composant Microsoft Edge WebView2 est introuvable.\nInstalle « WebView2 Runtime » depuis le site de Microsoft, puis relance M87 Control.", "The Microsoft Edge WebView2 component is missing.\nInstall the \"WebView2 Runtime\" from Microsoft's website, then restart M87 Control."},
	"startup.fail": {"Impossible de démarrer : %v", "Unable to start: %v"},
}

func tr(key string, a ...any) string {
	t, ok := texts[key]
	if !ok {
		return key
	}
	s := t[0]
	if lang() == "en" {
		s = t[1]
	}
	if len(a) > 0 {
		return fmt.Sprintf(s, a...)
	}
	return s
}

// tErr : erreur dont le message suit la langue choisie au moment où il est affiché.
type tErr string

func (e tErr) Error() string { return tr(string(e)) }

const (
	errNotFound  = tErr("err.notFound")
	errDongleOff = tErr("err.dongleOff")
	errBluetooth = tErr("err.bluetooth")
	errRejected  = tErr("err.rejected")
	errNoReply   = tErr("err.noReply")
	errBusy      = tErr("err.busy")
)
