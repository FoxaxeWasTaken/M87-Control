//go:build windows

package main

// Native Windows HID access (SetupAPI + hid.dll).

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modHid   = windows.NewLazySystemDLL("hid.dll")
	modSetup = windows.NewLazySystemDLL("setupapi.dll")

	procHidDGetHidGuid         = modHid.NewProc("HidD_GetHidGuid")
	procHidDGetAttributes      = modHid.NewProc("HidD_GetAttributes")
	procHidDGetPreparsedData   = modHid.NewProc("HidD_GetPreparsedData")
	procHidDFreePreparsedData  = modHid.NewProc("HidD_FreePreparsedData")
	procHidPGetCaps            = modHid.NewProc("HidP_GetCaps")
	procHidDGetProductString   = modHid.NewProc("HidD_GetProductString")
	procHidDSetFeature         = modHid.NewProc("HidD_SetFeature")
	procHidDGetFeature         = modHid.NewProc("HidD_GetFeature")
	procHidDSetOutputReport    = modHid.NewProc("HidD_SetOutputReport")
	procSetupDiGetClassDevs    = modSetup.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumInterfaces  = modSetup.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetIfaceDetail  = modSetup.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyInfoList = modSetup.NewProc("SetupDiDestroyDeviceInfoList")
)

const (
	digcfPresent         = 0x02
	digcfDeviceInterface = 0x10
	hidpStatusSuccess    = 0x00110000
)

type spDeviceInterfaceData struct {
	CbSize   uint32
	Guid     windows.GUID
	Flags    uint32
	Reserved uintptr
}

type hiddAttributes struct {
	Size          uint32
	VendorID      uint16
	ProductID     uint16
	VersionNumber uint16
}

type hidpCaps struct {
	Usage, UsagePage                uint16
	InputLen, OutputLen, FeatureLen uint16
	Reserved                        [17]uint16
	Counts                          [10]uint16
}

type HIDInfo struct {
	Path                   string
	VID, PID               uint16
	UsagePage, Usage       uint16
	InLen, OutLen, FeatLen uint16
	Product                string
	Bluetooth              bool
}

type Connection int

const (
	ConnNone Connection = iota
	ConnBluetooth
	ConnDongleOff // dongle plugged in, keyboard off or asleep
	ConnDongle
	ConnCable
)

func (c Connection) String() string {
	return tr("conn." + c.Key())
}

func (c Connection) Key() string {
	return [...]string{"none", "bluetooth", "dongleOff", "dongle", "cable"}[c]
}

// CanSend reports whether commands can be sent. Over Bluetooth the M87 doesn't expose its
// configuration interface.
func (c Connection) CanSend() bool { return c == ConnCable || c == ConnDongle }

func openHID(path string, access, flags uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, flags, 0)
}

func enumerateHID() ([]HIDInfo, error) {
	var guid windows.GUID
	procHidDGetHidGuid.Call(uintptr(unsafe.Pointer(&guid)))

	set, _, e := procSetupDiGetClassDevs.Call(uintptr(unsafe.Pointer(&guid)), 0, 0,
		digcfPresent|digcfDeviceInterface)
	if windows.Handle(set) == windows.InvalidHandle {
		return nil, e
	}
	defer procSetupDiDestroyInfoList.Call(set)

	var out []HIDInfo
	for i := uintptr(0); ; i++ {
		var did spDeviceInterfaceData
		did.CbSize = uint32(unsafe.Sizeof(did))
		r, _, _ := procSetupDiEnumInterfaces.Call(set, 0, uintptr(unsafe.Pointer(&guid)), i,
			uintptr(unsafe.Pointer(&did)))
		if r == 0 {
			break
		}
		var need uint32
		procSetupDiGetIfaceDetail.Call(set, uintptr(unsafe.Pointer(&did)), 0, 0,
			uintptr(unsafe.Pointer(&need)), 0)
		if need < 8 {
			continue
		}
		buf := make([]uint64, (need+7)/8+1)
		*(*uint32)(unsafe.Pointer(&buf[0])) = 8 // cbSize of SP_DEVICE_INTERFACE_DETAIL_DATA_W on amd64
		r, _, _ = procSetupDiGetIfaceDetail.Call(set, uintptr(unsafe.Pointer(&did)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(need), 0, 0)
		if r == 0 {
			continue
		}
		n := (int(need) - 4) / 2
		path := windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Add(unsafe.Pointer(&buf[0]), 4)), n))
		if info, ok := describe(path); ok {
			out = append(out, info)
		}
	}
	return out, nil
}

func describe(path string) (HIDInfo, bool) {
	info := HIDInfo{Path: path}
	lp := strings.ToLower(path)
	info.Bluetooth = strings.Contains(lp, "{00001812-") || strings.Contains(lp, "{00001124-")

	h, err := openHID(path, 0, 0)
	if err != nil {
		return info, false
	}
	defer windows.CloseHandle(h)

	var attr hiddAttributes
	attr.Size = uint32(unsafe.Sizeof(attr))
	if r, _, _ := procHidDGetAttributes.Call(uintptr(h), uintptr(unsafe.Pointer(&attr))); r == 0 {
		return info, false
	}
	info.VID, info.PID = attr.VendorID, attr.ProductID

	var pp uintptr
	if r, _, _ := procHidDGetPreparsedData.Call(uintptr(h), uintptr(unsafe.Pointer(&pp))); r != 0 {
		var caps hidpCaps
		if s, _, _ := procHidPGetCaps.Call(pp, uintptr(unsafe.Pointer(&caps))); s == hidpStatusSuccess {
			info.UsagePage, info.Usage = caps.UsagePage, caps.Usage
			info.InLen, info.OutLen, info.FeatLen = caps.InputLen, caps.OutputLen, caps.FeatureLen
		}
		procHidDFreePreparsedData.Call(pp)
	}

	if info.VID == rkVID || info.Bluetooth {
		var name [128]uint16
		if r, _, _ := procHidDGetProductString.Call(uintptr(h), uintptr(unsafe.Pointer(&name[0])),
			uintptr(len(name)*2)); r != 0 {
			info.Product = windows.UTF16ToString(name[:])
		}
	}
	return info, true
}

func isRK(i HIDInfo) bool {
	if i.VID == rkVID {
		return true
	}
	// Over Bluetooth the M87 reports 046D:B35A.
	if i.Bluetooth && i.VID == rkBTVID && i.PID == rkBTPID {
		return true
	}
	p := strings.ToUpper(i.Product)
	return strings.Contains(p, "M87") || strings.Contains(p, "ROYAL KLUDGE")
}

// detect picks the connection mode: cable > Bluetooth > dongle. The dongle stays listed while
// plugged in, whereas Bluetooth HID collections only exist during an active connection.
func detect(list []HIDInfo) (Connection, []HIDInfo) {
	var cable, dongle, bt []HIDInfo
	for _, i := range list {
		switch {
		case i.VID == rkVID && i.PID == rkPIDDongle && !i.Bluetooth:
			dongle = append(dongle, i)
		case i.VID == rkVID && !i.Bluetooth:
			cable = append(cable, i)
		case i.Bluetooth && isRK(i):
			bt = append(bt, i)
		}
	}
	vendorFirst := func(s []HIDInfo) []HIDInfo {
		sort.SliceStable(s, func(a, b int) bool { return s[a].UsagePage >= 0xFF00 && s[b].UsagePage < 0xFF00 })
		return s
	}
	switch {
	case len(cable) > 0:
		return ConnCable, vendorFirst(cable)
	case len(bt) > 0:
		return ConnBluetooth, vendorFirst(bt)
	case len(dongle) > 0:
		return ConnDongle, vendorFirst(dongle)
	}
	return ConnNone, nil
}

// HidD_GetFeature / HidD_SetFeature can block forever when the keyboard doesn't answer, so
// every call runs with a deadline and reads are overlapped.

const ioTimeout = 2 * time.Second

// pendingIO keeps the buffers of cancelled, still-running operations alive.
var (
	pendingMu sync.Mutex
	pendingIO []any
)

type asyncOp struct {
	ov  windows.Overlapped
	buf []byte
}

type device struct {
	path  string
	h     windows.Handle // overlapped handle, used to read replies
	ev    windows.Handle
	sh    windows.Handle // synchronous handle reused for burst writes (image upload)
	stuck bool           // a call on sh never returned: don't close it
}

func openDevice(path string) (*device, error) {
	h, err := openHID(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_FLAG_OVERLAPPED)
	if err != nil {
		h, err = openHID(path, windows.GENERIC_WRITE, windows.FILE_FLAG_OVERLAPPED)
		if err != nil {
			return nil, err
		}
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return &device{path: path, h: h, ev: ev}, nil
}

func (d *device) Close() {
	windows.CloseHandle(d.h)
	windows.CloseHandle(d.ev)
	if d.sh != 0 && !d.stuck {
		windows.CloseHandle(d.sh)
	}
}

// setFeatureFast is setFeature on a handle opened once: reopening the device for each of the
// thousands of image pages was costly.
func (d *device) setFeatureFast(data []byte) error {
	if d.stuck {
		return errNoReply
	}
	if d.sh == 0 {
		h, err := openHID(d.path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0)
		if err != nil {
			return d.setFeature(data)
		}
		d.sh = h
	}
	buf := append([]byte(nil), data...)
	done := make(chan error, 1)
	go func() {
		r, _, e := procHidDSetFeature.Call(uintptr(d.sh), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if r == 0 {
			done <- e
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			logf("HID SetFeature rejected on %s: %v", d.path, err)
			return errRejected
		}
		return nil
	case <-time.After(ioTimeout):
		d.stuck = true
		logf("HID SetFeature timed out on %s", d.path)
		return errNoReply
	}
}

// finish waits for op and cancels it after the timeout.
func (d *device) finish(op *asyncOp, started error, timeout time.Duration) (uint32, error) {
	var n uint32
	if started != nil && started != windows.ERROR_IO_PENDING {
		return 0, started
	}
	r, _ := windows.WaitForSingleObject(op.ov.HEvent, uint32(timeout/time.Millisecond))
	if r != windows.WAIT_OBJECT_0 {
		windows.CancelIoEx(d.h, &op.ov)
		if r2, _ := windows.WaitForSingleObject(op.ov.HEvent, 300); r2 != windows.WAIT_OBJECT_0 {
			pendingMu.Lock()
			pendingIO = append(pendingIO, op) // Windows may still write to this buffer
			pendingMu.Unlock()
		}
		return 0, errNoReply
	}
	if err := windows.GetOverlappedResult(d.h, &op.ov, &n, false); err != nil {
		return 0, err
	}
	return n, nil
}

func (d *device) newOp(buf []byte) *asyncOp {
	windows.ResetEvent(d.ev)
	op := &asyncOp{buf: buf}
	op.ov.HEvent = d.ev
	return op
}

// hidSyncCall runs a synchronous HidD_* call on its own handle in a goroutine and stops
// waiting after the timeout. (Raw overlapped IOCTLs were rejected by the keyboard.)
func hidSyncCall(path, what string, fn func(h windows.Handle) (uintptr, error)) error {
	done := make(chan error, 1)
	go func() {
		h, err := openHID(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0)
		if err != nil {
			h, err = openHID(path, windows.GENERIC_WRITE, 0)
		}
		if err != nil {
			done <- fmt.Errorf("open: %w", err)
			return
		}
		defer windows.CloseHandle(h)
		if r, e := fn(h); r == 0 {
			done <- fmt.Errorf("%s: %v", what, e)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			logf("HID %s rejected on %s: %v", what, path, err)
			return errRejected
		}
		return nil
	case <-time.After(ioTimeout):
		logf("HID %s timed out on %s", what, path)
		return errNoReply
	}
}

func (d *device) setFeature(data []byte) error {
	buf := append([]byte(nil), data...)
	return hidSyncCall(d.path, "SetFeature", func(h windows.Handle) (uintptr, error) {
		r, _, e := procHidDSetFeature.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		return r, e
	})
}

func (d *device) getFeature(out []byte) error {
	buf := make([]byte, len(out))
	buf[0] = out[0]
	err := hidSyncCall(d.path, "GetFeature", func(h windows.Handle) (uintptr, error) {
		r, _, e := procHidDGetFeature.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		return r, e
	})
	if err == nil {
		copy(out, buf)
	}
	return err
}

func (d *device) write(data []byte) error {
	buf := append([]byte(nil), data...)
	return hidSyncCall(d.path, "SetOutputReport", func(h windows.Handle) (uintptr, error) {
		r, _, e := procHidDSetOutputReport.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if r != 0 {
			return r, nil
		}
		var n uint32
		if err := windows.WriteFile(h, buf, &n, nil); err == nil && n > 0 {
			return 1, nil
		}
		return 0, e
	})
}

func (d *device) read(size int, timeout time.Duration) ([]byte, error) {
	op := d.newOp(make([]byte, size))
	err := windows.ReadFile(d.h, op.buf, nil, &op.ov)
	n, err := d.finish(op, err, timeout)
	if err != nil {
		return nil, err
	}
	return op.buf[:n], nil
}

// link is a HID interface and the report format used to talk to it.
type link struct {
	conn  Connection
	info  HIDInfo
	wired bool // feature reports 0x09 (cable) or output reports 0x13 (wireless)
	size  int
}

func (l link) cmds() cmdSet {
	if l.wired {
		return wiredCmds
	}
	return wirelessCmds
}

func (l link) id() string { return fmt.Sprintf("%s|%v|%d", l.info.Path, l.wired, l.size) }

func linksFor(conn Connection, targets []HIDInfo) []link {
	var out []link
	for _, i := range targets {
		switch conn {
		case ConnCable:
			// Only the size declared by the interface: a longer report is silently truncated.
			if int(i.FeatLen) >= 8+payloadSize {
				out = append(out, link{conn, i, true, int(i.FeatLen)})
			}
		case ConnDongle:
			if i.UsagePage >= 0xFF00 && (i.OutLen == 0 || i.OutLen >= dongleSize) {
				out = append(out, link{conn, i, false, max(int(i.OutLen), dongleSize)})
			}
		case ConnBluetooth:
			// Unreachable while CanSend excludes Bluetooth; kept so BT can be retried if a
			// firmware ever exposes the vendor interface. Windows rejects undeclared formats.
			if i.UsagePage < 0xFF00 {
				continue
			}
			if i.OutLen >= dongleSize {
				out = append(out, link{conn, i, false, int(i.OutLen)})
			}
			if int(i.FeatLen) >= 8+payloadSize {
				out = append(out, link{conn, i, true, int(i.FeatLen)})
			}
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].id() == goodLink && out[b].id() != goodLink })
	return out
}

var (
	hidSem     = make(chan struct{}, 1) // one conversation with the keyboard at a time
	goodLink   string                   // last working link, persisted across restarts
	onGoodLink func(string)
)

func setGoodLink(id string) {
	if id == goodLink {
		return
	}
	goodLink = id
	if onGoodLink != nil {
		onGoodLink(id)
	}
}

func lockHID(wait time.Duration) bool {
	select {
	case hidSem <- struct{}{}:
		return true
	case <-time.After(wait):
		return false
	}
}

func unlockHID() { <-hidSem }

// withLink tries fn on each candidate link, last working one first.
func withLink(fn func(l link) error) (Connection, error) {
	if !lockHID(8 * time.Second) {
		return ConnNone, errBusy
	}
	defer unlockHID()
	list, err := enumerateHID()
	if err != nil {
		return ConnNone, tErr("err.enum")
	}
	conn, targets := detect(list)
	if conn == ConnNone {
		return conn, errNotFound
	}
	if conn == ConnBluetooth {
		return conn, errBluetooth
	}
	links := linksFor(conn, targets)
	if conn == ConnDongle && !awake(links) {
		return ConnDongleOff, errDongleOff
	}
	var last error
	for _, l := range links {
		if err := fn(l); err == nil {
			setGoodLink(l.id())
			return conn, nil
		} else {
			last = err
		}
	}
	switch {
	case conn == ConnBluetooth:
		return conn, errBluetooth
	case errors.Is(last, errNoReply):
		return conn, errNoReply
	}
	return conn, errRejected
}

func (l link) send(cmd byte, payload []byte) error {
	d, err := openDevice(l.info.Path)
	if err != nil {
		return errRejected
	}
	defer d.Close()
	return l.sendOn(d, cmd, payload)
}

func (l link) sendOn(d *device, cmd byte, payload []byte) error {
	if l.wired {
		pkts := wiredPackets(cmd, payload, l.size)
		if pkts == nil {
			return errRejected
		}
		for i, p := range pkts {
			if err := d.setFeature(p); err != nil {
				return err
			}
			if i < len(pkts)-1 {
				time.Sleep(6 * time.Millisecond)
			}
		}
		return nil
	}
	pkts := wirelessPackets(cmd, payload, l.size)
	for i, p := range pkts {
		if err := d.write(p); err != nil {
			return err
		}
		if i < len(pkts)-1 {
			time.Sleep(6 * time.Millisecond)
		}
	}
	return nil
}

// query sends a read request and returns n reply bytes.
func (l link) query(cmd byte, n int) ([]byte, error) {
	d, err := openDevice(l.info.Path)
	if err != nil {
		return nil, errRejected
	}
	defer d.Close()
	if l.wired {
		if err := d.setFeature(wiredPacket(cmd, nil, n, l.size)); err != nil {
			return nil, err
		}
		// The reply may span several reports (index in byte 5, length in 6-7).
		chunks := map[int][]byte{}
		total := 0
		for tries := 0; total < n && tries < n/max(l.size-8, 1)+4; tries++ {
			resp := make([]byte, l.size)
			resp[0] = wiredReportID
			if err := d.getFeature(resp); err != nil {
				return nil, err
			}
			if resp[1] != cmd {
				return nil, errNoReply
			}
			dl := int(resp[6]) | int(resp[7])<<8
			if dl <= 0 || dl > l.size-8 {
				dl = min(n, l.size-8)
			}
			idx := int(resp[5])
			if _, seen := chunks[idx]; !seen {
				chunks[idx] = append([]byte(nil), resp[8:8+dl]...)
				total += dl
			}
		}
		var out []byte
		for i := 0; i < len(chunks); i++ {
			out = append(out, chunks[i]...)
		}
		if len(out) < n {
			return nil, errNoReply
		}
		return out[:n], nil
	}

	// Wireless: the handle was opened before sending, so it receives the reply chunks.
	if err := l.sendOn(d, cmd, nil); err != nil {
		return nil, err
	}
	inLen := max(int(l.info.InLen), dongleSize)
	chunks := map[int][]byte{}
	total := 0
	deadline := time.Now().Add(1500 * time.Millisecond)
	for total < n && time.Now().Before(deadline) {
		buf, err := d.read(inLen, time.Until(deadline))
		if err != nil {
			break
		}
		if len(buf) < dongleSize || buf[1] != cmd {
			continue
		}
		idx, dl := int(buf[3]), int(buf[4]&0x0F)
		if _, seen := chunks[idx]; !seen {
			chunks[idx] = append([]byte(nil), buf[5:5+dl]...)
			total += dl
		}
	}
	var out []byte
	for i := 0; i < len(chunks); i++ {
		c, ok := chunks[i]
		if !ok {
			break
		}
		out = append(out, c...)
	}
	if len(out) < n {
		return nil, errNoReply
	}
	return out[:n], nil
}

func (l link) status() (bool, error) {
	d, err := openDevice(l.info.Path)
	if err != nil {
		return false, errRejected
	}
	defer d.Close()
	if err := l.sendOn(d, cmdGetStatus, nil); err != nil {
		return false, err
	}
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		buf, err := d.read(max(int(l.info.InLen), dongleSize), time.Until(deadline))
		if err != nil {
			return false, err
		}
		if len(buf) >= 6 && buf[1] == cmdGetStatus {
			return buf[5] == 1, nil
		}
	}
	return false, errNoReply
}

func awake(links []link) bool {
	for _, l := range links {
		on, err := l.status()
		if err == nil {
			setGoodLink(l.id())
			return on
		}
		if errors.Is(err, errNoReply) {
			return false // right interface, but the keyboard doesn't answer
		}
	}
	return false
}

func uniqueSizes(s ...int) []int {
	var out []int
	seen := map[int]bool{}
	for _, v := range s {
		if v > 0 && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// detectNow returns the connection mode, checking that the keyboard answers behind the dongle.
func detectNow() Connection {
	list, err := enumerateHID()
	if err != nil {
		return ConnNone
	}
	c, targets := detect(list)
	if c != ConnDongle {
		return c
	}
	if !lockHID(2 * time.Second) {
		return c
	}
	defer unlockHID()
	if !awake(linksFor(c, targets)) {
		return ConnDongleOff
	}
	return c
}

func syncScreen(t time.Time, volume int) (Connection, error) {
	payload := buildPayload(t, volume)
	return withLink(func(l link) error { return l.send(cmdSetScreen, payload) })
}

func readLighting() (Lighting, Connection, error) {
	var res Lighting
	conn, err := withLink(func(l link) error {
		prof, err := l.query(l.cmds().getLED, profileSize)
		if err != nil {
			return err
		}
		if !validProfile(prof) {
			logf("profile without signature via %s: % x", l.id(), prof)
			return errNoReply
		}
		tab, _ := l.query(l.cmds().getTab, tableSize) // optional
		res = parseProfile(prof, tab)
		return nil
	})
	return res, conn, err
}

// applyLighting writes the settings on top of the profile just read from the keyboard.
func applyLighting(want Lighting) (Connection, error) {
	return withLink(func(l link) error {
		prof, err := l.query(l.cmds().getLED, profileSize)
		if err != nil || !validProfile(prof) {
			// Without an intact profile we could overwrite undocumented settings: write nothing.
			logf("unreadable profile via %s (%v): nothing written", l.id(), err)
			if err == nil {
				err = errNoReply
			}
			return err
		}
		if want.Effect != 0 && want.Color != colorRainbow {
			var tab []byte
			if prof != nil {
				tab, _ = l.query(l.cmds().getTab, tableSize)
			}
			if t, dirty := patchColorTable(tab, want); dirty {
				if err := l.send(l.cmds().setTab, t); err != nil {
					return err
				}
				time.Sleep(30 * time.Millisecond)
			}
		}
		if err := l.send(l.cmds().setLED, patchProfile(prof, want)); err != nil {
			logf("profile write rejected via %s (feat %d, out %d): %v", l.id(), l.info.FeatLen, l.info.OutLen, err)
			return err
		}
		logf("settings applied (%s, %s): %+v", l.conn.Key(), l.id(), want)
		return nil
	})
}

func diagnostic() string {
	var b strings.Builder
	list, err := enumerateHID()
	if err != nil {
		fmt.Fprintf(&b, "enumeration error: %v\n", err)
		return b.String()
	}
	conn, _ := detect(list)
	fmt.Fprintf(&b, "%s %s — detected: %s — active link: %s\n", appTitle, appVersion, conn.Key(), redact(goodLink))
	fmt.Fprintf(&b, "%d HID interfaces\n\n", len(list))
	for _, i := range list {
		if !isRK(i) {
			continue
		}
		fmt.Fprintf(&b, "VID %04X PID %04X  page %04X usage %02X  in %d out %d feat %d  BT=%v  %q\n  %s\n",
			i.VID, i.PID, i.UsagePage, i.Usage, i.InLen, i.OutLen, i.FeatLen, i.Bluetooth, i.Product, redact(i.Path))
	}
	return b.String()
}

var errCableOnly = tErr("err.cableOnly")
var errCancelled = tErr("err.cancelled")
var errScreenAck = tErr("err.screenAck")

func waitAck(d *device, inLen int, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		buf, err := d.read(inLen, time.Until(deadline))
		if err != nil {
			return nil, err
		}
		if ack, _ := isScreenAck(buf); ack {
			return buf, nil
		}
	}
	return nil, errNoReply
}

// drain discards pending input reports.
func drain(d *device, inLen int) {
	for i := 0; i < 64; i++ {
		if _, err := d.read(inLen, 20*time.Millisecond); err != nil {
			return
		}
	}
}

// uploadScreen sends RGB565 240x135 frames to the screen (USB cable only).
func uploadScreen(frames [][]byte, delayMs int, progress func(done, total int), cancelled func() bool) (msPerChunk int, err error) {
	if len(frames) == 0 {
		return 0, errRejected
	}
	if len(frames) > screenMaxFrames {
		frames = frames[:screenMaxFrames]
	}
	if !lockHID(10 * time.Second) {
		return 0, errBusy
	}
	defer unlockHID()

	list, err := enumerateHID()
	if err != nil {
		return 0, tErr("err.enum")
	}
	conn, targets := detect(list)
	switch conn {
	case ConnNone:
		return 0, errNotFound
	case ConnCable:
	default:
		return 0, errCableOnly
	}

	var last error = errRejected
	for _, l := range linksFor(conn, targets) {
		if l.size < screenReport || l.info.InLen == 0 {
			continue
		}
		ms, err := uploadOn(l, frames, delayMs, progress, cancelled)
		if err == nil || errors.Is(err, errCancelled) {
			if err == nil {
				setGoodLink(l.id())
			}
			return ms, err
		}
		last = err
		if !errors.Is(err, errRejected) {
			break // right link, but the upload failed midway
		}
	}
	return 0, last
}

func uploadOn(l link, frames [][]byte, delayMs int, progress func(done, total int), cancelled func() bool) (int, error) {
	d, err := openDevice(l.info.Path)
	if err != nil {
		return 0, errRejected
	}
	defer d.Close()
	inLen := int(l.info.InLen)
	drain(d, inLen)

	abort := func() {
		d.setFeatureFast(wiredPacket(cmdGifParam, gifParamPayload(gifAbort, 0, 100), 5, l.size))
		waitAck(d, inLen, time.Second)
	}

	if err := d.setFeatureFast(wiredPacket(cmdGifParam, gifParamPayload(gifStart, len(frames), delayMs), 5, l.size)); err != nil {
		return 0, err
	}
	if _, err := waitAck(d, inLen, 3*time.Second); err != nil {
		logf("screen: no ack at start via %s: %v", l.id(), err)
		return 0, errRejected // probably not the right interface
	}
	logf("screen: sending %d frame(s), %d ms, via %s", len(frames), delayMs, l.id())

	// Each 512-byte page is acknowledged by the screen before the next one.
	perFrame := (screenFrameSize + screenChunk - 1) / screenChunk
	total, done := len(frames)*perFrame, 0
	start := time.Now()
	var sendTime, ackTime time.Duration
	for fi, frame := range frames {
		if len(frame) != screenFrameSize {
			abort()
			return 0, errRejected
		}
		for ci := 0; ci < perFrame; ci++ {
			if cancelled() {
				abort()
				return 0, errCancelled
			}
			part := frame[ci*screenChunk : min((ci+1)*screenChunk, len(frame))]
			pkt := screenPagePacket(fi, ci, part)
			ok := false
			for try := 0; try < 3 && !ok; try++ {
				t0 := time.Now()
				if err := d.setFeatureFast(pkt); err != nil {
					continue
				}
				t1 := time.Now()
				if ack, err := waitAck(d, inLen, 2*time.Second); err == nil {
					_, ok = isScreenAck(ack)
				}
				sendTime += t1.Sub(t0)
				ackTime += time.Since(t1)
			}
			if !ok {
				logf("screen: page %d of frame %d not acknowledged", ci, fi+1)
				abort()
				return 0, errScreenAck
			}
			done++
			progress(done, total)
		}
	}

	d.setFeatureFast(wiredPacket(cmdGifParam, gifParamPayload(gifFinish, len(frames), delayMs), 5, l.size))
	waitAck(d, inLen, 3*time.Second)
	ms := int(time.Since(start).Milliseconds()) / max(total, 1)
	logf("screen: upload done in %s (%d pages, %d ms/page: send %d ms, ack wait %d ms)",
		time.Since(start).Round(time.Second), total, ms,
		sendTime.Milliseconds()/int64(max(total, 1)), ackTime.Milliseconds()/int64(max(total, 1)))
	return ms, nil
}

// readRawProfile returns the 128-byte profile as is (diagnostics).
func readRawProfile() ([]byte, Connection, error) {
	var out []byte
	conn, err := withLink(func(l link) error {
		p, err := l.query(l.cmds().getLED, profileSize)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, conn, err
}

func hexDump(b []byte) string {
	var sb strings.Builder
	for i := 0; i < len(b); i += 16 {
		fmt.Fprintf(&sb, "%03d  % x\n", i, b[i:min(i+16, len(b))])
	}
	return sb.String()
}
