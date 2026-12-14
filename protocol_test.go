package main

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

// Valeurs de référence produites par la version Python (rk_m87_clock.py) pour
// le lundi 14/12/2026 17:22:38, volume 50 — version qui fonctionne sur le clavier.
func TestPackets(t *testing.T) {
	ts := time.Date(2026, 12, 14, 17, 22, 38, 0, time.Local)
	p := buildPayload(ts, 50)
	if got := hex.EncodeToString(p); got != "320000ea070c0e11162601000000" {
		t.Fatalf("payload = %s", got)
	}
	if got := hex.EncodeToString(buildDongleReport(p, 20)); got != "130b01000e320000ea070c0e11162601000000b8" {
		t.Fatalf("dongle = %s", got)
	}
	w := buildWiredReport(p, 65)
	if len(w) != 65 || hex.EncodeToString(w[:22]) != "090b000001000e00320000ea070c0e11162601000000" {
		t.Fatalf("wired = %s", hex.EncodeToString(w))
	}
}

func TestWirelessChunks(t *testing.T) {
	pk := wirelessPackets(0x04, make([]byte, 128), 20)
	if len(pk) != 10 || pk[9][4] != 128-9*14 || pk[0][2] != 10 || pk[3][3] != 3 {
		t.Fatalf("découpage incorrect : %d paquets", len(pk))
	}
}

func TestProfileRoundTrip(t *testing.T) {
	in := Lighting{Effect: 2, Brightness: 3, Speed: 1, Color: colorCustom, Custom: "#d4af37", Debounce: 1, Sleep: 40, ScreenLang: 1, IdleScreen: 2}
	prof := patchProfile(nil, in)
	tab, dirty := patchColorTable(nil, in)
	if !dirty {
		t.Fatal("la table aurait dû changer")
	}
	out := parseProfile(prof, tab)
	if out != in {
		t.Fatalf("aller-retour : %+v != %+v", out, in)
	}
	// Une couleur de la palette reste une couleur de la palette.
	in2 := Lighting{Effect: 11, Brightness: 5, Speed: 4, Color: 2, Debounce: 4, Sleep: 0, ScreenLang: 0, IdleScreen: 1}
	if got := parseProfile(patchProfile(prof, in2), tab); got != in2 {
		t.Fatalf("aller-retour 2 : %+v != %+v", got, in2)
	}
	// Éteint
	off := parseProfile(patchProfile(prof, Lighting{Effect: 0, Debounce: 4, Sleep: 10, ScreenLang: -1, IdleScreen: -1}), tab)
	if off.Effect != 0 || off.Brightness != 0 {
		t.Fatalf("éteint : %+v", off)
	}
}

func TestWiredChunks(t *testing.T) {
	if got := wiredPackets(0x04, make([]byte, 128), 520); len(got) != 1 || len(got[0]) != 520 || got[0][6] != 128 {
		t.Fatal("520 octets : un seul paquet attendu")
	}
	pk := wiredPackets(0x04, make([]byte, 128), 65)
	if len(pk) != 3 || len(pk[0]) != 65 || pk[0][4] != 3 || pk[2][5] != 2 || pk[2][6] != 128-2*57 {
		t.Fatalf("65 octets : découpage incorrect (%d paquets)", len(pk))
	}
}

func TestScreenPackets(t *testing.T) {
	// Début d'envoi : 57 images à 80 ms -> mode 1 dans les 2 bits de poids fort.
	if got := hex.EncodeToString(gifParamPayload(gifStart, 57, 80)); got != "4039005000" {
		t.Fatalf("gif start = %s", got)
	}
	if got := hex.EncodeToString(gifParamPayload(gifAbort, 0, 100)); got != "8000006400" {
		t.Fatalf("gif abort = %s", got)
	}
	// Dernier morceau d'une image : 64800 - 126*512 = 288 octets.
	data := make([]byte, 288)
	for i := range data {
		data[i] = byte(i)
	}
	// somme de 0..255 + 0..31 = 32640 + 496 = 33136 -> 0x70 ; inversée -> 0x8f
	p := screenPagePacket(3, 126, data)
	if len(p) != 520 || hex.EncodeToString(p[:10]) != "090c00037e8f20010001" {
		t.Fatalf("page = %s", hex.EncodeToString(p[:10]))
	}
	if screenFrameSize != 64800 || (screenFrameSize+screenChunk-1)/screenChunk != 127 {
		t.Fatal("taille d'image inattendue")
	}
	if ack, ok := isScreenAck([]byte{0x09, 0x0A, 0x06, 0x01}); !ack || !ok {
		t.Fatal("ACK non reconnu")
	}
}

// Les octets au rôle inconnu (langue de l'écran…) doivent rester intacts.
func TestProfileKeepsUnknownBytes(t *testing.T) {
	base := defaultProfile()
	base[5], base[11], base[0x38], base[0x39], base[40], base[100] = 2, 7, 0x12, 0x34, 0x55, 0x66
	p := patchProfile(base, Lighting{Effect: 3, Brightness: 4, Speed: 1, Color: 2, Debounce: 1, Sleep: 20, ScreenLang: -1, IdleScreen: -1})
	for _, i := range []int{5, 11, 0x38, 0x39, 40, 100} {
		if p[i] != base[i] {
			t.Fatalf("octet %d modifié : %#x -> %#x", i, base[i], p[i])
		}
	}
	if p[10] != 3 || p[6] != 16 || p[2] != 1 || p[24] != 20 {
		t.Fatal("réglages connus non appliqués")
	}
}

// Profils réellement lus sur le clavier (relevés A, B, C) : chinois/heure, anglais/heure, anglais/GIF.
func TestRealProfiles(t *testing.T) {
	const a = "0003010100001403070007000100000000000000040400ff0a00000000000000030000000000000000000000000000000000000100000001000013471447144714471447143714371447144714471437144714471447144714471447144714470447074707470744074407440744074407440744040404040404040404045aa5"
	p, err := hex.DecodeString(a)
	if err != nil || len(p) != 128 {
		t.Fatalf("profil de test invalide (%d octets)", len(p))
	}
	if !validProfile(p) {
		t.Fatal("signature 5a a5 non reconnue")
	}
	l := parseProfile(p, nil)
	if l.ScreenLang != 0 || l.IdleScreen != 1 || l.Effect != 7 || l.Debounce != 1 || l.Sleep != 10 {
		t.Fatalf("lecture A : %+v", l)
	}
	// Passer en anglais + GIF ne doit changer que les octets 53 et 51.
	l.ScreenLang, l.IdleScreen = 1, 2
	q := patchProfile(p, l)
	for i := range p {
		want := p[i]
		switch i {
		case profScreenLang:
			want = 1
		case profIdleScreen:
			want = 2
		}
		if q[i] != want {
			t.Fatalf("octet %d : %#x, attendu %#x", i, q[i], want)
		}
	}
	bad := append([]byte(nil), p...)
	bad[127] = 0
	if validProfile(bad) {
		t.Fatal("profil sans signature accepté")
	}
}

func TestRedact(t *testing.T) {
	in := `\\?\hid#{00001812-0000-1000-8000-00805f9b34fb}_dev_vid&02046d_pid&b35a_rev&0011_ff2d0012406b&col01#d&c78cbe0&0&0000`
	out := redact(in)
	if strings.Contains(strings.ToLower(out), "ff2d0012406b") {
		t.Fatalf("adresse non masquée : %s", out)
	}
	if !strings.Contains(out, "vid&02046d_pid&b35a") || !strings.Contains(out, "{00001812-0000-1000-8000-00805f9b34fb}") {
		t.Fatalf("masquage trop large : %s", out)
	}
	usb := `\\?\hid#vid_258a&pid_01d6&mi_01&col07#c&18739e8a&0&0006#{4d1e55b2-f16f-11cf-88cb-001111000030}`
	if redact(usb) != usb {
		t.Fatalf("chemin USB modifié : %s", redact(usb))
	}
}
