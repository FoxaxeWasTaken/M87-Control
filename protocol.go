package main

// Protocole du RK Royal Kludge M87.
// Repris du projet open source rkm87-linux (github.com/vyrgozunqk/rkm87-linux),
// identifiants USB/Bluetooth relevés sur le clavier d'Axel.

import (
	"fmt"
	"time"
)

const (
	rkVID       = 0x258A
	rkPIDWired  = 0x01D6 // câble USB (0x01A2 sur d'autres révisions)
	rkPIDDongle = 0x0150 // dongle 2.4 GHz
	rkBTVID     = 0x046D // identifiant annoncé en Bluetooth
	rkBTPID     = 0xB35A

	wiredReportID  = 0x09 // feature report (câble)
	dongleReportID = 0x13 // output report (sans fil)
	dongleSize     = 20
	chunkSize      = 14
	payloadSize    = 14

	cmdSetScreen = 0x0B // heure + volume, identique filaire / sans fil
	cmdGetStatus = 0x07 // sans fil : le clavier est-il allumé et éveillé ? (réponse octet 5 = 1)

	profileSize = 128 // profil d'éclairage / options
	tableSize   = 420 // table de couleurs : 20 effets x 7 couleurs x RVB
)

// Commandes qui diffèrent entre câble et sans fil.
type cmdSet struct{ setLED, getLED, setTab, getTab byte }

var (
	wiredCmds    = cmdSet{setLED: 0x04, getLED: 0x84, setTab: 0x0A, getTab: 0x8A}
	wirelessCmds = cmdSet{setLED: 0x04, getLED: 0x44, setTab: 0x09, getTab: 0x49}
)

// ------------------------------------------------------------------ paquets

// buildPayload construit les 14 octets de l'heure.
func buildPayload(t time.Time, volume int) []byte {
	volume = clamp(volume, 0, 100)
	p := make([]byte, payloadSize)
	p[0] = byte(volume)
	p[3] = byte(t.Year() & 0xFF)
	p[4] = byte(t.Year() >> 8)
	p[5] = byte(t.Month())
	p[6] = byte(t.Day())
	p[7] = byte(t.Hour())
	p[8] = byte(t.Minute())
	p[9] = byte(t.Second())
	p[10] = byte(t.Weekday()) // dimanche = 0
	return p
}

// wiredPacket : feature report filaire (size = taille totale, ID inclus).
// dataLen est la longueur annoncée (pour une requête de lecture, la taille attendue).
func wiredPacket(cmd byte, payload []byte, dataLen, size int) []byte {
	return wiredPacketN(cmd, payload, dataLen, size, 1, 0)
}

func wiredPacketN(cmd byte, payload []byte, dataLen, size, n, idx int) []byte {
	if size < 8+len(payload) {
		size = 8 + len(payload)
	}
	b := make([]byte, size)
	b[0] = wiredReportID
	b[1] = cmd
	b[4] = byte(n)   // nombre de paquets
	b[5] = byte(idx) // index
	b[6] = byte(dataLen)
	b[7] = byte(dataLen >> 8)
	copy(b[8:], payload)
	return b
}

// wiredPackets découpe une commande filaire quand elle ne tient pas dans un seul rapport
// (interfaces à 65 octets : 57 octets utiles par paquet).
func wiredPackets(cmd byte, payload []byte, size int) [][]byte {
	room := size - 8
	if room <= 0 {
		return nil
	}
	if len(payload) <= room {
		return [][]byte{wiredPacket(cmd, payload, len(payload), size)}
	}
	n := (len(payload) + room - 1) / room
	out := make([][]byte, 0, n)
	for i := 0; i < n; i++ {
		part := payload[i*room : min((i+1)*room, len(payload))]
		out = append(out, wiredPacketN(cmd, part, len(part), size, n, i))
	}
	return out
}

// wirelessPackets découpe une commande en output reports de 20 octets (14 octets utiles).
func wirelessPackets(cmd byte, payload []byte, size int) [][]byte {
	if size < dongleSize {
		size = dongleSize
	}
	n := (len(payload) + chunkSize - 1) / chunkSize
	if n == 0 {
		n = 1
	}
	out := make([][]byte, 0, n)
	for i := 0; i < n; i++ {
		start := i * chunkSize
		end := min(start+chunkSize, len(payload))
		chunk := payload[start:end]
		b := make([]byte, size)
		b[0] = dongleReportID
		b[1] = cmd
		b[2] = byte(n)
		b[3] = byte(i)
		b[4] = byte(len(chunk) & 0x0F)
		copy(b[5:19], chunk)
		var sum byte
		for _, v := range b[:19] {
			sum += v
		}
		b[19] = sum
		out = append(out, b)
	}
	return out
}

func buildWiredReport(payload []byte, size int) []byte {
	return wiredPacket(cmdSetScreen, payload, len(payload), size)
}

func buildDongleReport(payload []byte, size int) []byte {
	return wirelessPackets(cmdSetScreen, payload, size)[0]
}

// ------------------------------------------------------------------ éclairage et options

// Lighting : réglages lisibles / modifiables depuis l'interface.
type Lighting struct {
	Effect     int    `json:"effect"`     // 0 = éteint, 1..17
	Brightness int    `json:"brightness"` // 0..5
	Speed      int    `json:"speed"`      // 0..4
	Color      int    `json:"color"`      // 0..6 couleurs, 7 arc-en-ciel, 8 personnalisée
	Custom     string `json:"custom"`     // "#rrggbb" si Color == 8
	Debounce   int    `json:"debounce"`   // 1 (jeu) ou 4 (bureau) ms
	Sleep      int    `json:"sleep"`      // 0 (jamais), 10, 20, 40, 60 min
	ScreenLang int    `json:"screenLang"` // langue de l'écran : 0 chinois, 1 anglais, -1 inconnue (inchangée)
	IdleScreen int    `json:"idleScreen"` // écran de veille : 1 heure, 2 image/GIF, -1 inconnu (inchangé)
}

// Octets du profil relevés sur le clavier d'Axel en comparant trois lectures.
const (
	profScreenLang = 53 // 0 = chinois, 1 = anglais
	profIdleScreen = 51 // 1 = heure, 2 = image / GIF
	profSig0       = 126
	profSig1       = 127 // le profil se termine par 5a a5
)

// validProfile : profil complet et intact (signature 5a a5 en fin de profil).
func validProfile(p []byte) bool {
	return len(p) >= profileSize && p[profSig0] == 0x5a && p[profSig1] == 0xa5
}

const colorRainbow, colorCustom = 7, 8

var paletteRGB = [7][3]byte{
	{255, 0, 0}, {0, 255, 0}, {0, 0, 255}, {255, 255, 0}, {255, 50, 130}, {0, 255, 255}, {255, 255, 255},
}

func (l *Lighting) normalize() {
	l.Effect = clamp(l.Effect, 0, 17)
	l.Brightness = clamp(l.Brightness, 0, 5)
	l.Speed = clamp(l.Speed, 0, 4)
	l.Color = clamp(l.Color, 0, 8)
	if l.Debounce != 1 {
		l.Debounce = 4
	}
	switch l.Sleep {
	case 0, 10, 20, 40, 60:
	default:
		l.Sleep = 10
	}
	if l.ScreenLang != 0 && l.ScreenLang != 1 {
		l.ScreenLang = -1
	}
	if l.IdleScreen != 1 && l.IdleScreen != 2 {
		l.IdleScreen = -1
	}
}

// defaultProfile : profil complet tel que le construit rkm87-linux (si la lecture échoue).
func defaultProfile() []byte {
	b := make([]byte, profileSize)
	b[2], b[3] = 4, 4
	b[24] = 10
	b[profScreenLang], b[profIdleScreen] = 1, 1
	b[profSig0], b[profSig1] = 0x5a, 0xa5
	for eff := 1; eff <= 20; eff++ {
		o := 56 + eff*2
		if o+1 < profileSize {
			b[o] = 20
			b[o+1] = 2<<4 | 7
		}
	}
	return b
}

// parseProfile lit le profil (128 o) et, si fourni, la table de couleurs (420 o).
func parseProfile(p, tab []byte) Lighting {
	l := Lighting{Effect: 1, Brightness: 5, Speed: 2, Color: colorRainbow, Debounce: 4, Sleep: 10, ScreenLang: -1, IdleScreen: -1}
	if len(p) < profileSize {
		return l
	}
	if v := int(p[profScreenLang]); v == 0 || v == 1 {
		l.ScreenLang = v
	}
	if v := int(p[profIdleScreen]); v == 1 || v == 2 {
		l.IdleScreen = v
	}
	switch {
	case p[3] == 1 || p[3] == 4:
		l.Debounce = int(p[3])
	case p[2] == 1 || p[2] == 4:
		l.Debounce = int(p[2])
	}
	switch p[24] {
	case 0, 10, 20, 40, 60:
		l.Sleep = int(p[24])
	}
	eff := int(p[10])
	if p[6] == 0 || eff == 0 || eff > 17 {
		l.Effect, l.Brightness = 0, 0
		if eff > 17 {
			l.Effect, l.Brightness = 1, 5 // mode "touche par touche" non géré ici
		}
		return l
	}
	l.Effect = eff
	o := 56 + eff*2
	bright, speed, pal := int(p[6]), int(p[7]), int(p[8])
	if o+1 < profileSize && p[o] > 0 {
		bright, speed, pal = int(p[o]), int(p[o+1]>>4), int(p[o+1]&0x0F)
	}
	l.Brightness = clamp((bright+2)/4, 1, 5)
	l.Speed = clamp(speed, 0, 4)
	l.Color = clamp(pal, 0, 7)
	if l.Color < colorRainbow && len(tab) >= tableSize {
		s := eff*21 + l.Color*3
		rgb := [3]byte{tab[s], tab[s+1], tab[s+2]}
		if rgb != paletteRGB[l.Color] && rgb != [3]byte{} {
			l.Color = colorCustom
			l.Custom = fmt.Sprintf("#%02x%02x%02x", rgb[0], rgb[1], rgb[2])
		}
	}
	return l
}

// patchProfile modifie un profil existant (ou le profil par défaut) avec les réglages l.
func patchProfile(base []byte, l Lighting) []byte {
	l.normalize()
	p := make([]byte, profileSize)
	if len(base) >= profileSize && !allZero(base[:profileSize]) {
		copy(p, base)
	} else {
		copy(p, defaultProfile())
	}
	p[2], p[3] = byte(l.Debounce), byte(l.Debounce)
	p[24] = byte(l.Sleep)
	if l.ScreenLang >= 0 {
		p[profScreenLang] = byte(l.ScreenLang)
	}
	if l.IdleScreen >= 0 {
		p[profIdleScreen] = byte(l.IdleScreen)
	}

	off := l.Effect == 0 || l.Brightness == 0
	pal := l.Color
	if pal == colorCustom {
		pal = 0 // la couleur perso est écrite dans l'emplacement 0 de l'effet
	}
	bright := l.Brightness * 4
	eff := l.Effect
	if off {
		bright, eff = 0, 0
	}
	// Seuls les octets dont le rôle est connu sont modifiés : le profil contient aussi des
	// réglages non documentés (dont la langue de l'écran). Les remettre à zéro faisait passer
	// l'écran en chinois au redémarrage du clavier.
	wasCustom := p[9] == 1 || p[10] == 18 || p[10] == 19
	p[6] = byte(bright)
	p[7] = byte(l.Speed)
	p[8] = byte(pal)
	p[10] = byte(eff)
	if wasCustom { // on quitte le mode touche par touche : on défait ce qu'il avait posé
		p[9], p[11], p[0x38], p[0x39] = 0, 0, 0, 0
	}
	slot := l.Effect
	if slot == 0 {
		slot = 1
	}
	o := 56 + slot*2
	if o+1 < profileSize {
		p[o] = byte(bright)
		p[o+1] = byte(l.Speed&0x0F)<<4 | byte(pal&0x0F)
	}
	return p
}

// patchColorTable s'assure que la couleur choisie est bien dans la table. Renvoie la table et si elle a changé.
func patchColorTable(tab []byte, l Lighting) ([]byte, bool) {
	if l.Effect == 0 || l.Color == colorRainbow {
		return tab, false
	}
	t := make([]byte, tableSize)
	dirty := false
	if len(tab) >= tableSize {
		copy(t, tab)
	} else {
		dirty = true
		for eff := 0; eff < 20; eff++ {
			for s, rgb := range paletteRGB {
				copy(t[eff*21+s*3:], rgb[:])
			}
		}
	}
	for eff := 1; eff <= 17; eff++ {
		if allZero(t[eff*21 : eff*21+21]) {
			for s, rgb := range paletteRGB {
				copy(t[eff*21+s*3:], rgb[:])
			}
			dirty = true
		}
	}
	slot, rgb := l.Color, [3]byte{}
	if l.Color == colorCustom {
		slot = 0
		var r, g, b uint8
		if _, err := fmt.Sscanf(l.Custom, "#%02x%02x%02x", &r, &g, &b); err != nil {
			return t, dirty
		}
		rgb = [3]byte{r, g, b}
	} else {
		rgb = paletteRGB[slot]
	}
	s := l.Effect*21 + slot*3
	if [3]byte{t[s], t[s+1], t[s+2]} != rgb {
		copy(t[s:], rgb[:])
		dirty = true
	}
	return t, dirty
}

// ------------------------------------------------------------------ utilitaires

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// ------------------------------------------------------------------ écran (image / GIF)

const (
	cmdDataPage     = 0x0C // filaire : un morceau de 512 octets d'une image
	cmdGifParam     = 0x0D // filaire : début / fin / abandon d'un envoi
	screenW         = 240
	screenH         = 135
	screenFrameSize = screenW * screenH * 2 // RGB565 gros-boutiste
	screenChunk     = 512
	screenMaxFrames = 100
	screenReport    = 520
)

const (
	gifFinish = 0
	gifStart  = 1
	gifAbort  = 2
)

// gifParamPayload : charge utile de la commande 0x0D (mode, nombre d'images, délai).
func gifParamPayload(mode, frames, delayMs int) []byte {
	return []byte{byte(mode&0x03) << 6, byte(frames), byte(frames >> 8), byte(delayMs), byte(delayMs >> 8)}
}

// screenPagePacket : rapport 0x0C de 520 octets contenant un morceau d'image.
// [3] index d'image, [4] index du morceau, [5] somme de contrôle inversée, [6..7] longueur.
func screenPagePacket(frame, chunk int, data []byte) []byte {
	b := make([]byte, screenReport)
	b[0] = wiredReportID
	b[1] = cmdDataPage
	b[3] = byte(frame)
	b[4] = byte(chunk)
	var sum byte
	for _, v := range data {
		sum += v
	}
	b[5] = ^sum
	b[6] = byte(len(data))
	b[7] = byte(len(data) >> 8)
	copy(b[8:], data)
	return b
}

// isScreenAck : accusé de réception de l'écran (rapport d'entrée 09 0A …), réussi si octet 3 = 1.
func isScreenAck(p []byte) (ack, ok bool) {
	if len(p) >= 4 && p[0] == wiredReportID && p[1] == 0x0A {
		return true, p[3] == 0x01
	}
	return false, false
}
