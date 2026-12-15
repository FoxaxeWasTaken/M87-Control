package main

// Royal Kludge RK M87 HID protocol.
// Ported from rkm87-linux (github.com/vyrgozunqk/rkm87-linux); USB and Bluetooth IDs
// and the extra profile bytes were measured on a real keyboard.

import (
	"fmt"
	"time"
)

const (
	rkVID       = 0x258A
	rkPIDWired  = 0x01D6 // other revisions use 0x01A2
	rkPIDDongle = 0x0150
	rkBTVID     = 0x046D // IDs reported over Bluetooth
	rkBTPID     = 0xB35A

	wiredReportID  = 0x09 // feature report
	dongleReportID = 0x13 // output / input report
	dongleSize     = 20
	chunkSize      = 14
	payloadSize    = 14

	cmdSetScreen = 0x0B // date, time and volume
	cmdGetStatus = 0x07 // dongle only: reply byte 5 is 1 when the keyboard is awake

	profileSize = 128
	tableSize   = 420 // 20 effects x 7 colors x RGB
)

type cmdSet struct{ setLED, getLED, setTab, getTab byte }

var (
	wiredCmds    = cmdSet{setLED: 0x04, getLED: 0x84, setTab: 0x0A, getTab: 0x8A}
	wirelessCmds = cmdSet{setLED: 0x04, getLED: 0x44, setTab: 0x09, getTab: 0x49}
)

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
	p[10] = byte(t.Weekday()) // Sunday = 0
	return p
}

// wiredPacket builds a feature report of size bytes (report ID included). dataLen is the
// announced length: the payload size, or for a read request the expected reply size.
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
	b[4] = byte(n) // packet count
	b[5] = byte(idx)
	b[6] = byte(dataLen)
	b[7] = byte(dataLen >> 8)
	copy(b[8:], payload)
	return b
}

// wiredPackets splits a command that doesn't fit in one report (a 65-byte report carries
// 57 payload bytes).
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

// wirelessPackets splits a command into 20-byte reports carrying 14 payload bytes each.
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

// Lighting holds the settings the UI can read and change.
type Lighting struct {
	Effect     int    `json:"effect"`     // 0 = off, 1..17
	Brightness int    `json:"brightness"` // 0..5
	Speed      int    `json:"speed"`      // 0..4
	Color      int    `json:"color"`      // 0..6 preset, 7 multicolor, 8 custom
	Custom     string `json:"custom"`     // "#rrggbb" when Color == 8
	Debounce   int    `json:"debounce"`   // ms: 1 (gaming) or 4 (office)
	Sleep      int    `json:"sleep"`      // minutes, 0 = never
}

// Profile bytes found by diffing raw reads. The keyboard reports the screen language and
// page here but ignores writes to them, so they are never changed.
const (
	profScreenLang = 53 // 0 = Chinese, 1 = English
	profScreenPage = 51 // 1 = clock, 2 = image
	profSig0       = 126
	profSig1       = 127 // a valid profile ends with 5a a5
)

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
}

// defaultProfile mirrors rkm87-linux's fresh profile. Only used by tests: the app never writes a profile it couldn't read.
func defaultProfile() []byte {
	b := make([]byte, profileSize)
	b[2], b[3] = 4, 4
	b[24] = 10
	b[profScreenLang], b[profScreenPage] = 1, 1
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

// parseProfile decodes a profile and, when given, the color table (to detect custom colors).
func parseProfile(p, tab []byte) Lighting {
	l := Lighting{Effect: 1, Brightness: 5, Speed: 2, Color: colorRainbow, Debounce: 4, Sleep: 10}
	if len(p) < profileSize {
		return l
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
			l.Effect, l.Brightness = 1, 5 // per-key custom mode isn't supported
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

// patchProfile applies l to a profile read from the keyboard.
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

	off := l.Effect == 0 || l.Brightness == 0
	pal := l.Color
	if pal == colorCustom {
		pal = 0 // the custom color is stored in the effect's slot 0
	}
	bright := l.Brightness * 4
	eff := l.Effect
	if off {
		bright, eff = 0, 0
	}
	// Only known bytes are changed: the profile also holds undocumented settings, and
	// zeroing them once switched the screen to Chinese after a power cycle.
	wasCustom := p[9] == 1 || p[10] == 18 || p[10] == 19
	p[6] = byte(bright)
	p[7] = byte(l.Speed)
	p[8] = byte(pal)
	p[10] = byte(eff)
	if wasCustom { // leaving per-key mode: undo what it set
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

// patchColorTable makes sure the chosen color is in the table and reports whether it changed.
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

// Screen image upload (USB cable only).
const (
	cmdDataPage     = 0x0C // one 512-byte page of a frame
	cmdGifParam     = 0x0D // start / finish / abort
	screenW         = 240
	screenH         = 135
	screenFrameSize = screenW * screenH * 2 // RGB565, big-endian
	screenChunk     = 512
	screenMaxFrames = 100
	screenReport    = 520
)

const (
	gifFinish = 0
	gifStart  = 1
	gifAbort  = 2
)

func gifParamPayload(mode, frames, delayMs int) []byte {
	return []byte{byte(mode&0x03) << 6, byte(frames), byte(frames >> 8), byte(delayMs), byte(delayMs >> 8)}
}

// screenPagePacket: [3] frame index, [4] page index, [5] inverted checksum, [6..7] length.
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

// isScreenAck recognizes the screen's acknowledgment input report (09 0A …); byte 3 = 1 means OK.
func isScreenAck(p []byte) (ack, ok bool) {
	if len(p) >= 4 && p[0] == wiredReportID && p[1] == 0x0A {
		return true, p[3] == 0x01
	}
	return false, false
}
