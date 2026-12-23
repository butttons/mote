package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// ---------------------------------------------------------------------------
// Minimal pure-Go bplist00 encoder / decoder (stdlib only)

func bplistEncode(v any) ([]byte, error) {
	var objs []any
	var add func(val any) int
	add = func(val any) int {
		idx := len(objs)
		objs = append(objs, val)
		switch x := val.(type) {
		case []any:
			for _, elem := range x {
				add(elem)
			}
		case map[string]any:
			for k, elem := range x {
				add(k)
				add(elem)
			}
		}
		return idx
	}

	// Build a deterministic representation where container elements point to indices.
	type encodedObj struct {
		kind int
		val  any
		refs []int // for array: element refs; for dict: key refs followed by val refs
	}
	var eobjs []encodedObj
	var build func(val any) int
	build = func(val any) int {
		idx := len(eobjs)
		switch x := val.(type) {
		case nil:
			eobjs = append(eobjs, encodedObj{kind: 0, val: nil})
		case bool:
			eobjs = append(eobjs, encodedObj{kind: 1, val: x})
		case int:
			eobjs = append(eobjs, encodedObj{kind: 2, val: int64(x)})
		case int64:
			eobjs = append(eobjs, encodedObj{kind: 2, val: x})
		case uint:
			eobjs = append(eobjs, encodedObj{kind: 2, val: int64(x)})
		case uint64:
			eobjs = append(eobjs, encodedObj{kind: 2, val: int64(x)})
		case float64:
			eobjs = append(eobjs, encodedObj{kind: 3, val: x})
		case []byte:
			cp := make([]byte, len(x))
			copy(cp, x)
			eobjs = append(eobjs, encodedObj{kind: 4, val: cp})
		case string:
			eobjs = append(eobjs, encodedObj{kind: 5, val: x})
		case []any:
			eobjs = append(eobjs, encodedObj{kind: 10})
			refs := make([]int, len(x))
			for i, elem := range x {
				refs[i] = build(elem)
			}
			eobjs[idx].refs = refs
		case map[string]any:
			eobjs = append(eobjs, encodedObj{kind: 13})
			n := len(x)
			keys := make([]string, 0, n)
			for k := range x {
				keys = append(keys, k)
			}
			refs := make([]int, n*2)
			for i, k := range keys {
				refs[i] = build(k)
			}
			for i, k := range keys {
				refs[n+i] = build(x[k])
			}
			eobjs[idx].refs = refs
		default:
			return -1
		}
		return idx
	}

	_ = add
	if build(v) < 0 {
		return nil, fmt.Errorf("bplist: unsupported type %T", v)
	}

	numObjs := len(eobjs)
	refSize := uint8(1)
	if numObjs > 0xff {
		refSize = 2
	}
	if numObjs > 0xffff {
		refSize = 4
	}

	var buf bytes.Buffer
	buf.WriteString("bplist00")
	offsets := make([]uint64, numObjs)

	writeCount := func(high byte, n int) {
		if n < 15 {
			buf.WriteByte(high | byte(n))
			return
		}
		buf.WriteByte(high | 0x0f)
		if n <= 0xff {
			buf.WriteByte(0x10)
			buf.WriteByte(byte(n))
		} else if n <= 0xffff {
			buf.WriteByte(0x11)
			var b [2]byte
			binary.BigEndian.PutUint16(b[:], uint16(n))
			buf.Write(b[:])
		} else {
			buf.WriteByte(0x12)
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], uint32(n))
			buf.Write(b[:])
		}
	}

	writeRef := func(ref int) {
		switch refSize {
		case 1:
			buf.WriteByte(byte(ref))
		case 2:
			var b [2]byte
			binary.BigEndian.PutUint16(b[:], uint16(ref))
			buf.Write(b[:])
		case 4:
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], uint32(ref))
			buf.Write(b[:])
		}
	}

	for i, obj := range eobjs {
		offsets[i] = uint64(buf.Len())
		switch obj.kind {
		case 0: // null
			buf.WriteByte(0x00)
		case 1: // bool
			if obj.val.(bool) {
				buf.WriteByte(0x09)
			} else {
				buf.WriteByte(0x08)
			}
		case 2: // int
			n := obj.val.(int64)
			if n >= 0 && n <= 0xff {
				buf.WriteByte(0x10)
				buf.WriteByte(byte(n))
			} else if n >= 0 && n <= 0xffff {
				buf.WriteByte(0x11)
				var b [2]byte
				binary.BigEndian.PutUint16(b[:], uint16(n))
				buf.Write(b[:])
			} else if n >= 0 && n <= 0xffffffff {
				buf.WriteByte(0x12)
				var b [4]byte
				binary.BigEndian.PutUint32(b[:], uint32(n))
				buf.Write(b[:])
			} else {
				buf.WriteByte(0x13)
				var b [8]byte
				binary.BigEndian.PutUint64(b[:], uint64(n))
				buf.Write(b[:])
			}
		case 3: // float64
			buf.WriteByte(0x23)
			var b [8]byte
			binary.BigEndian.PutUint64(b[:], math.Float64bits(obj.val.(float64)))
			buf.Write(b[:])
		case 4: // data
			data := obj.val.([]byte)
			writeCount(0x40, len(data))
			buf.Write(data)
		case 5: // string
			s := obj.val.(string)
			isASCII := true
			for j := 0; j < len(s); j++ {
				if s[j] >= 0x80 {
					isASCII = false
					break
				}
			}
			if isASCII {
				writeCount(0x50, len(s))
				buf.WriteString(s)
			} else {
				u16 := utf16.Encode([]rune(s))
				writeCount(0x60, len(u16))
				for _, ch := range u16 {
					var b [2]byte
					binary.BigEndian.PutUint16(b[:], ch)
					buf.Write(b[:])
				}
			}
		case 10: // array
			writeCount(0xa0, len(obj.refs))
			for _, ref := range obj.refs {
				writeRef(ref)
			}
		case 13: // dict
			n := len(obj.refs) / 2
			writeCount(0xd0, n)
			for _, ref := range obj.refs {
				writeRef(ref)
			}
		}
	}

	offsetTableOffset := uint64(buf.Len())
	offsetSize := uint8(1)
	if offsetTableOffset > 0xff {
		offsetSize = 2
	}
	if offsetTableOffset > 0xffff {
		offsetSize = 4
	}
	if offsetTableOffset > 0xffffffff {
		offsetSize = 8
	}

	for _, off := range offsets {
		switch offsetSize {
		case 1:
			buf.WriteByte(byte(off))
		case 2:
			var b [2]byte
			binary.BigEndian.PutUint16(b[:], uint16(off))
			buf.Write(b[:])
		case 4:
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], uint32(off))
			buf.Write(b[:])
		case 8:
			var b [8]byte
			binary.BigEndian.PutUint64(b[:], off)
			buf.Write(b[:])
		}
	}

	var trailer [32]byte
	trailer[6] = offsetSize
	trailer[7] = refSize
	binary.BigEndian.PutUint64(trailer[8:16], uint64(numObjs))
	binary.BigEndian.PutUint64(trailer[16:24], 0) // topObject = 0
	binary.BigEndian.PutUint64(trailer[24:32], offsetTableOffset)
	buf.Write(trailer[:])
	return buf.Bytes(), nil
}

func bplistDecode(data []byte) (any, error) {
	if len(data) < 40 || string(data[:8]) != "bplist00" {
		return nil, errors.New("bplist: invalid header")
	}
	trailer := data[len(data)-32:]
	offsetSize := int(trailer[6])
	refSize := int(trailer[7])
	numObjs := binary.BigEndian.Uint64(trailer[8:16])
	topObj := binary.BigEndian.Uint64(trailer[16:24])
	offsetTableOffset := binary.BigEndian.Uint64(trailer[24:32])

	if offsetSize == 0 || offsetSize > 8 || refSize == 0 || refSize > 8 {
		return nil, errors.New("bplist: invalid trailer sizes")
	}
	tableEnd := offsetTableOffset + numObjs*uint64(offsetSize)
	if tableEnd > uint64(len(data)-32) || topObj >= numObjs {
		return nil, errors.New("bplist: corrupt trailer")
	}

	readUint := func(pos uint64, size int) uint64 {
		var v uint64
		for i := 0; i < size; i++ {
			v = (v << 8) | uint64(data[pos+uint64(i)])
		}
		return v
	}

	offsets := make([]uint64, numObjs)
	for i := uint64(0); i < numObjs; i++ {
		offsets[i] = readUint(offsetTableOffset+i*uint64(offsetSize), offsetSize)
	}

	var decodeObj func(idx uint64, depth int) (any, error)
	decodeObj = func(idx uint64, depth int) (any, error) {
		if depth > 64 {
			return nil, errors.New("bplist: max nesting depth exceeded")
		}
		if idx >= numObjs {
			return nil, errors.New("bplist: object index out of range")
		}
		pos := offsets[idx]
		if pos >= offsetTableOffset {
			return nil, errors.New("bplist: object offset out of range")
		}
		marker := data[pos]
		pos++
		kind := marker & 0xf0
		info := marker & 0x0f

		readLength := func() (uint64, error) {
			if info < 0x0f {
				return uint64(info), nil
			}
			if pos >= offsetTableOffset {
				return 0, errors.New("bplist: truncated length")
			}
			intMarker := data[pos]
			pos++
			if intMarker&0xf0 != 0x10 {
				return 0, errors.New("bplist: invalid length int marker")
			}
			size := 1 << (intMarker & 0x0f)
			if pos+uint64(size) > offsetTableOffset {
				return 0, errors.New("bplist: truncated length value")
			}
			v := readUint(pos, size)
			pos += uint64(size)
			return v, nil
		}

		switch kind {
		case 0x00:
			switch info {
			case 0x00, 0x0f:
				return nil, nil
			case 0x08:
				return false, nil
			case 0x09:
				return true, nil
			default:
				return nil, nil
			}
		case 0x10: // int
			size := 1 << info
			if pos+uint64(size) > offsetTableOffset {
				return nil, errors.New("bplist: truncated int")
			}
			v := readUint(pos, size)
			if size == 8 {
				return int64(v), nil
			}
			return int64(v), nil
		case 0x20: // real
			size := 1 << info
			if pos+uint64(size) > offsetTableOffset {
				return nil, errors.New("bplist: truncated real")
			}
			if size == 4 {
				return float64(math.Float32frombits(uint32(readUint(pos, 4)))), nil
			}
			if size == 8 {
				return math.Float64frombits(readUint(pos, 8)), nil
			}
			return nil, errors.New("bplist: unsupported real size")
		case 0x40: // data
			n, err := readLength()
			if err != nil {
				return nil, err
			}
			if pos+n > offsetTableOffset {
				return nil, errors.New("bplist: truncated data")
			}
			out := make([]byte, n)
			copy(out, data[pos:pos+n])
			return out, nil
		case 0x50: // ASCII string
			n, err := readLength()
			if err != nil {
				return nil, err
			}
			if pos+n > offsetTableOffset {
				return nil, errors.New("bplist: truncated ascii string")
			}
			return string(data[pos : pos+n]), nil
		case 0x60: // UTF-16BE string
			n, err := readLength()
			if err != nil {
				return nil, err
			}
			byteLen := n * 2
			if pos+byteLen > offsetTableOffset {
				return nil, errors.New("bplist: truncated utf16 string")
			}
			u16 := make([]uint16, n)
			for i := uint64(0); i < n; i++ {
				u16[i] = binary.BigEndian.Uint16(data[pos+i*2 : pos+i*2+2])
			}
			return string(utf16.Decode(u16)), nil
		case 0xa0: // array
			n, err := readLength()
			if err != nil {
				return nil, err
			}
			if pos+n*uint64(refSize) > offsetTableOffset {
				return nil, errors.New("bplist: truncated array")
			}
			arr := make([]any, n)
			for i := uint64(0); i < n; i++ {
				ref := readUint(pos+i*uint64(refSize), refSize)
				val, err := decodeObj(ref, depth+1)
				if err != nil {
					return nil, err
				}
				arr[i] = val
			}
			return arr, nil
		case 0xd0: // dict
			n, err := readLength()
			if err != nil {
				return nil, err
			}
			need := n * 2 * uint64(refSize)
			if pos+need > offsetTableOffset {
				return nil, errors.New("bplist: truncated dict")
			}
			m := make(map[string]any, n)
			keysStart := pos
			valsStart := pos + n*uint64(refSize)
			for i := uint64(0); i < n; i++ {
				kref := readUint(keysStart+i*uint64(refSize), refSize)
				vref := readUint(valsStart+i*uint64(refSize), refSize)
				kval, err := decodeObj(kref, depth+1)
				if err != nil {
					return nil, err
				}
				ks, _ := kval.(string)
				vval, err := decodeObj(vref, depth+1)
				if err != nil {
					return nil, err
				}
				m[ks] = vval
			}
			return m, nil
		default:
			return nil, fmt.Errorf("bplist: unsupported marker 0x%02x", marker)
		}
	}

	return decodeObj(topObj, 0)
}

// ---------------------------------------------------------------------------
// Socket framing

const maxPlistFrameSize = 16 * 1024 * 1024

func writePlistFrame(w io.Writer, msg map[string]any) error {
	payload, err := bplistEncode(msg)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

func readPlistFrame(r io.Reader) (map[string]any, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(hdr[:])
	if length == 0 || length > maxPlistFrameSize {
		return nil, fmt.Errorf("webinspectord: invalid frame length %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	decoded, err := bplistDecode(payload)
	if err != nil {
		return nil, err
	}
	m, ok := decoded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("webinspectord: expected dict frame, got %T", decoded)
	}
	return m, nil
}

// ---------------------------------------------------------------------------
// webinspectord RPC client

var (
	rwiSocketCacheMu sync.Mutex
	rwiSocketCache   = map[string]string{}
)

func resolveRwiSocketPath(ctx context.Context, udid string) (string, error) {
	rwiSocketCacheMu.Lock()
	if p, ok := rwiSocketCache[udid]; ok && p != "" {
		rwiSocketCacheMu.Unlock()
		return p, nil
	}
	rwiSocketCacheMu.Unlock()

	cmd := exec.CommandContext(ctx, "xcrun", "simctl", "getenv", udid, "RWI_LISTEN_SOCKET")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("simctl getenv RWI_LISTEN_SOCKET: %w", err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", errors.New("RWI_LISTEN_SOCKET is empty")
	}
	rwiSocketCacheMu.Lock()
	rwiSocketCache[udid] = p
	rwiSocketCacheMu.Unlock()
	return p, nil
}

// webinspectord (launchd on-demand) exits as soon as its last client
// disconnects ("Shutting Down, last client disconnected"). A cold respawn is
// throttled/slow (seconds), so a per-snapshot connect/close cycle would time
// out on every call. We hold one idle keepalive connection per simulator so the
// daemon stays resident and captures take milliseconds.
var (
	rwiKeepaliveMu sync.Mutex
	rwiKeepalive   = map[string]net.Conn{}
)

// ensureWebInspectorKeepalive opens (once per simulator) a long-lived idle
// connection to webinspectord. It never blocks: the unix socket is owned by
// launchd, so dial succeeds even while webinspectord is still launching.
func ensureWebInspectorKeepalive(udid, socketPath string) {
	rwiKeepaliveMu.Lock()
	defer rwiKeepaliveMu.Unlock()
	if _, ok := rwiKeepalive[udid]; ok {
		return
	}
	conn, err := net.DialTimeout("unix", socketPath, time.Second)
	if err != nil {
		return
	}
	if err := writePlistFrame(conn, map[string]any{
		"__selector": "_rpc_reportIdentifier:",
		"__argument": map[string]any{"WIRConnectionIdentifierKey": newWebInspectorUUID()},
	}); err != nil {
		conn.Close()
		return
	}
	rwiKeepalive[udid] = conn
	go func() {
		defer func() {
			conn.Close()
			rwiKeepaliveMu.Lock()
			if rwiKeepalive[udid] == conn {
				delete(rwiKeepalive, udid)
			}
			rwiKeepaliveMu.Unlock()
			// Socket path may change if the simulator was rebooted.
			rwiSocketCacheMu.Lock()
			delete(rwiSocketCache, udid)
			rwiSocketCacheMu.Unlock()
		}()
		var hdr [4]byte
		for {
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return
			}
			n := int64(binary.BigEndian.Uint32(hdr[:]))
			if n > maxPlistFrameSize {
				return
			}
			if _, err := io.CopyN(io.Discard, conn, n); err != nil {
				return
			}
		}
	}()
}

func newWebInspectorUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08X-%04X-%04X-%04X-%012X",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

const webinspectordDOMExtractJS = `JSON.stringify((function(){
  var sels = 'h1,h2,h3,h4,h5,h6,a,button,input,textarea,select,label,[role=button],[role=link],p,span,div,li';
  var nodes = document.querySelectorAll(sels);
  var out = [];
  var inViewport = [];
  var offScreen = [];
  var max = 500;
  var vh = window.innerHeight || 0;
  if (document.title) {
    out.push({
      role: 'webView',
      label: document.title,
      value: String(location.href || ''),
      id: '',
      x: 0,
      y: 0,
      width: Math.round(window.innerWidth),
      height: Math.round(vh)
    });
  }
  for (var i = 0; i < nodes.length; i++) {
    var el = nodes[i];
    var r = el.getBoundingClientRect();
    if (!r || r.width <= 0 || r.height <= 0) continue;
    var tag = (el.tagName || '').toLowerCase();
    var isLeafText = (tag === 'p' || tag === 'span' || tag === 'div' || tag === 'li');
    if (isLeafText && el.children && el.children.length > 0) continue;
    var isFormControl = (tag === 'input' || tag === 'textarea' || tag === 'select');
    var label = '';
    if (isFormControl) {
      label = el.getAttribute('aria-label') || el.getAttribute('placeholder') || '';
      if (!label && el.id) {
        var forLbl = document.querySelector('label[for="' + String(el.id).replace(/"/g, '\\"') + '"]');
        if (forLbl && forLbl.innerText) label = forLbl.innerText;
      }
      if (!label && el.closest) {
        var wrapLbl = el.closest('label');
        if (wrapLbl && wrapLbl.innerText) {
          label = wrapLbl.innerText;
          var ownVal = el.value ? String(el.value) : '';
          if (ownVal && label.indexOf(ownVal) !== -1) {
            label = label.replace(ownVal, '');
          }
        }
      }
      if (!label) label = el.innerText || el.value || '';
      label = String(label).trim();
    } else {
      label = (el.getAttribute('aria-label') || el.innerText || el.getAttribute('placeholder') || el.value || '').trim();
    }
    if (label.length > 200) label = label.slice(0, 200);
    if (!label && !isFormControl) continue;
    var role = el.getAttribute('role') || '';
    if (!role) {
      if (tag === 'a') role = 'link';
      else if (tag === 'button') role = 'button';
      else if (tag === 'input') {
        var t = (el.getAttribute('type') || '').toLowerCase();
        if (t === 'checkbox') role = 'checkbox';
        else if (t === 'radio') role = 'radio';
        else if (t === 'submit' || t === 'button' || t === 'reset') role = 'button';
        else role = 'textfield';
      }
      else if (tag === 'textarea') role = 'textfield';
      else if (tag === 'select') role = 'combobox';
      else if (tag[0] === 'h' && tag.length === 2) role = 'heading';
      else role = 'staticText';
    }
    var item = {
      role: role,
      label: label,
      value: (el.value || '').toString(),
      id: el.id || '',
      x: Math.round(r.x),
      y: Math.round(r.y),
      width: Math.round(r.width),
      height: Math.round(r.height)
    };
    if (r.bottom >= 0 && r.top <= vh) {
      inViewport.push(item);
    } else {
      offScreen.push(item);
    }
  }
  for (var j = 0; j < inViewport.length && out.length < max; j++) {
    out.push(inViewport[j]);
  }
  for (var k = 0; k < offScreen.length && out.length < max; k++) {
    out.push(offScreen[k]);
  }
  return out;
})())`

type webInspectorDOMItem struct {
	Role   string  `json:"role"`
	Label  string  `json:"label"`
	Value  string  `json:"value"`
	ID     string  `json:"id"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func asBoolActive(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case uint64:
		return x != 0
	case int:
		return x != 0
	default:
		return false
	}
}

func pickAppID(apps map[string]any, foregroundBundleID string) string {
	var safariID, activeID, firstID string
	for k, raw := range apps {
		info, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		appID, _ := info["WIRApplicationIdentifierKey"].(string)
		if appID == "" {
			appID = k
		}
		if firstID == "" {
			firstID = appID
		}
		bundleID, _ := info["WIRApplicationBundleIdentifierKey"].(string)
		if foregroundBundleID != "" && bundleID == foregroundBundleID {
			return appID
		}
		if bundleID == "com.apple.mobilesafari" && safariID == "" {
			safariID = appID
		}
		if asBoolActive(info["WIRIsApplicationActiveKey"]) && activeID == "" {
			activeID = appID
		}
	}
	if safariID != "" {
		return safariID
	}
	if activeID != "" {
		return activeID
	}
	return firstID
}

func appBundleID(apps map[string]any, appID string) string {
	for k, raw := range apps {
		info, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := info["WIRApplicationIdentifierKey"].(string)
		if id == "" {
			id = k
		}
		if id == appID {
			b, _ := info["WIRApplicationBundleIdentifierKey"].(string)
			return b
		}
	}
	return ""
}

func pageIDNum(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case uint64:
		return int64(x), true
	case int:
		return int64(x), true
	case float64:
		return int64(x), true
	default:
		return 0, false
	}
}

func pickPageID(listing map[string]any) (any, bool) {
	var activeWebID any
	var activeWebNum int64
	hasActiveWeb := false

	var bestWebID any
	var bestWebNum int64
	hasWeb := false

	var fallback any
	var fallbackNum int64
	hasFallback := false

	for _, raw := range listing {
		page, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		pageID, hasID := page["WIRPageIdentifierKey"]
		if !hasID {
			continue
		}
		num, hasNum := pageIDNum(pageID)
		if !hasFallback || (hasNum && num > fallbackNum) {
			fallback = pageID
			fallbackNum = num
			hasFallback = true
		}
		pageType, _ := page["WIRTypeKey"].(string)
		if pageType == "WIRTypeWebPage" || pageType == "WIRTypeWeb" {
			if asBoolActive(page["WIRIsActiveKey"]) {
				if !hasActiveWeb || (hasNum && num > activeWebNum) {
					activeWebID = pageID
					activeWebNum = num
					hasActiveWeb = true
				}
			}
			if !hasWeb || (hasNum && num > bestWebNum) {
				bestWebID = pageID
				bestWebNum = num
				hasWeb = true
			}
		}
	}
	if hasActiveWeb {
		return activeWebID, true
	}
	if hasWeb {
		return bestWebID, true
	}
	return fallback, hasFallback
}

// CaptureIosWebElements extracts visible DOM elements from Safari or an active
// WKWebView on an iOS simulator via webinspectord's RWI_LISTEN_SOCKET.
func CaptureIosWebElements(ctx context.Context, udid, foregroundBundleID string, screenWidth, screenHeight int) ([]AxElement, error) {
	if udid == "" {
		return nil, errors.New("webinspectord: empty udid")
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	socketPath, err := resolveRwiSocketPath(ctx, udid)
	if err != nil {
		return nil, err
	}
	ensureWebInspectorKeepalive(udid, socketPath)
	return CaptureIosWebElementsFromSocket(ctx, socketPath, foregroundBundleID, screenWidth, screenHeight)
}

// WebEvalResult is the normalized result of evaluating JavaScript in a web view
// (Safari/WKWebView via webinspectord on iOS, Chrome via CDP on Android).
type WebEvalResult struct {
	OK        bool   `json:"ok"`
	Value     any    `json:"value,omitempty"`
	Type      string `json:"type,omitempty"`
	Exception string `json:"exception,omitempty"`
}

func parseWebEvalRPC(rpc map[string]any) *WebEvalResult {
	if errObj, ok := rpc["error"].(map[string]any); ok {
		msg, _ := errObj["message"].(string)
		if msg == "" {
			msg = "Runtime.evaluate error"
		}
		return &WebEvalResult{OK: false, Exception: msg}
	}
	res, _ := rpc["result"].(map[string]any)
	if exc, ok := res["exceptionDetails"].(map[string]any); ok {
		msg, _ := exc["text"].(string)
		if excObj, ok := exc["exception"].(map[string]any); ok {
			if desc, _ := excObj["description"].(string); desc != "" {
				msg = desc
			}
		}
		if msg == "" {
			msg = "JavaScript exception"
		}
		return &WebEvalResult{OK: false, Exception: msg}
	}
	valObj, _ := res["result"].(map[string]any)
	valType, _ := valObj["type"].(string)
	if valType == "" {
		valType = "undefined"
	}
	return &WebEvalResult{
		OK:    true,
		Value: valObj["value"],
		Type:  valType,
	}
}

// EvalIosWebJS evaluates a JavaScript expression in Safari or an active WKWebView
// on an iOS simulator via webinspectord's RWI_LISTEN_SOCKET.
func EvalIosWebJS(ctx context.Context, udid, expression string) (*WebEvalResult, error) {
	if udid == "" {
		return nil, errors.New("webinspectord: empty udid")
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	socketPath, err := resolveRwiSocketPath(ctx, udid)
	if err != nil {
		return nil, err
	}
	ensureWebInspectorKeepalive(udid, socketPath)
	return EvalIosWebJSFromSocket(ctx, socketPath, "", expression)
}

// EvalIosWebJSFromSocket connects directly to a webinspectord Unix domain socket
// and evaluates expression via Runtime.evaluate (with returnByValue: true).
func EvalIosWebJSFromSocket(ctx context.Context, socketPath, foregroundBundleID, expression string) (*WebEvalResult, error) {
	rpc, _, err := evalWebInspectorRPC(ctx, socketPath, foregroundBundleID, expression)
	if err != nil {
		return nil, err
	}
	return parseWebEvalRPC(rpc), nil
}

// CaptureIosWebElementsFromSocket connects directly to a webinspectord Unix
// domain socket path and runs the RPC handshake + Runtime.evaluate DOM query.
func CaptureIosWebElementsFromSocket(ctx context.Context, socketPath, foregroundBundleID string, screenWidth, screenHeight int) ([]AxElement, error) {
	_ = screenWidth
	_ = screenHeight
	rpc, appBundle, err := evalWebInspectorRPC(ctx, socketPath, foregroundBundleID, webinspectordDOMExtractJS)
	if err != nil {
		return nil, err
	}
	yOffset := 0.0
	if foregroundBundleID == "com.apple.mobilesafari" || appBundle == "com.apple.mobilesafari" {
		yOffset = 59.0
	}
	items, err := parseEvaluateDOMItems(rpc)
	if err != nil {
		return nil, err
	}
	elements := make([]AxElement, 0, len(items))
	for _, item := range items {
		if item.Width <= 0 || item.Height <= 0 {
			continue
		}
		elements = append(elements, AxElement{
			Role:       item.Role,
			Label:      item.Label,
			Value:      item.Value,
			Identifier: item.ID,
			Frame: AxElementFrame{
				X: item.X,
				Y: item.Y + yOffset,
				W: item.Width,
				H: item.Height,
			},
			Enabled: true,
		})
	}
	return elements, nil
}

func evalWebInspectorRPC(ctx context.Context, socketPath, foregroundBundleID, expression string) (map[string]any, string, error) {
	dialer := net.Dialer{Timeout: 1 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, "", err
	}
	defer conn.Close()

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(5 * time.Second)
	}
	_ = conn.SetDeadline(deadline)

	connID := newWebInspectorUUID()
	if err := writePlistFrame(conn, map[string]any{
		"__selector": "_rpc_reportIdentifier:",
		"__argument": map[string]any{
			"WIRConnectionIdentifierKey": connID,
		},
	}); err != nil {
		return nil, "", err
	}

	// Step 1: discover connected application
	var appID, appBundle string
	for appID == "" {
		msg, err := readPlistFrame(conn)
		if err != nil {
			return nil, "", fmt.Errorf("step1 app list: %w", err)
		}
		sel, _ := msg["__selector"].(string)
		arg, _ := msg["__argument"].(map[string]any)
		switch sel {
		case "_rpc_reportConnectedApplicationList:":
			if apps, ok := arg["WIRApplicationDictionaryKey"].(map[string]any); ok {
				appID = pickAppID(apps, foregroundBundleID)
				appBundle = appBundleID(apps, appID)
			}
		case "_rpc_applicationConnected:":
			if id, ok := arg["WIRApplicationIdentifierKey"].(string); ok && id != "" {
				bundleID, _ := arg["WIRApplicationBundleIdentifierKey"].(string)
				if foregroundBundleID == "" || bundleID == foregroundBundleID || bundleID == "com.apple.mobilesafari" || asBoolActive(arg["WIRIsApplicationActiveKey"]) {
					appID = id
					appBundle = bundleID
				}
			}
		}
	}

	// Step 2: request page listing
	if err := writePlistFrame(conn, map[string]any{
		"__selector": "_rpc_forwardGetListing:",
		"__argument": map[string]any{
			"WIRConnectionIdentifierKey":  connID,
			"WIRApplicationIdentifierKey": appID,
		},
	}); err != nil {
		return nil, "", err
	}

	var pageID any
	for pageID == nil {
		msg, err := readPlistFrame(conn)
		if err != nil {
			return nil, "", fmt.Errorf("step2 listing (app=%s): %w", appID, err)
		}
		sel, _ := msg["__selector"].(string)
		if sel != "_rpc_applicationSentListing:" {
			continue
		}
		arg, _ := msg["__argument"].(map[string]any)
		// webinspectord pushes unsolicited listings for every connected app
		// (e.g. an empty one for the WebContent process); only trust ours.
		if listedApp, _ := arg["WIRApplicationIdentifierKey"].(string); listedApp != appID {
			continue
		}
		listing, _ := arg["WIRListingKey"].(map[string]any)
		if id, ok := pickPageID(listing); ok {
			pageID = id
		} else {
			return nil, "", errors.New("webinspectord: no web page found in listing")
		}
	}

	// Step 3: setup socket
	senderID := newWebInspectorUUID()
	if err := writePlistFrame(conn, map[string]any{
		"__selector": "_rpc_forwardSocketSetup:",
		"__argument": map[string]any{
			"WIRConnectionIdentifierKey":  connID,
			"WIRApplicationIdentifierKey": appID,
			"WIRPageIdentifierKey":        pageID,
			"WIRSenderKey":                senderID,
			"WIRAutomaticallyPause":       false,
		},
	}); err != nil {
		return nil, "", err
	}

	// Step 4: send Runtime.evaluate
	evalReq, _ := json.Marshal(map[string]any{
		"id":     1,
		"method": "Runtime.evaluate",
		"params": map[string]any{
			"expression":    expression,
			"returnByValue": true,
		},
	})
	sendSocketData := func(data []byte) error {
		return writePlistFrame(conn, map[string]any{
			"__selector": "_rpc_forwardSocketData:",
			"__argument": map[string]any{
				"WIRConnectionIdentifierKey":  connID,
				"WIRApplicationIdentifierKey": appID,
				"WIRPageIdentifierKey":        pageID,
				"WIRSenderKey":                senderID,
				"WIRSocketDataKey":            data,
			},
		})
	}
	if err := sendSocketData(evalReq); err != nil {
		return nil, "", err
	}

	// Step 5: read responses (handling iOS 16+ Target.targetCreated wrapping)
	sentTargetEval := map[string]bool{}

	for {
		msg, err := readPlistFrame(conn)
		if err != nil {
			return nil, "", fmt.Errorf("step3 data (app=%s page=%v targets=%d): %w", appID, pageID, len(sentTargetEval), err)
		}
		sel, _ := msg["__selector"].(string)
		if sel != "_rpc_applicationSentData:" {
			continue
		}
		arg, _ := msg["__argument"].(map[string]any)
		rawData, _ := arg["WIRMessageDataKey"].([]byte)
		if len(rawData) == 0 {
			continue
		}
		var rpc map[string]any
		if err := json.Unmarshal(rawData, &rpc); err != nil {
			continue
		}

		if method, _ := rpc["method"].(string); method == "Target.targetCreated" {
			params, _ := rpc["params"].(map[string]any)
			tinfo, _ := params["targetInfo"].(map[string]any)
			targetID, _ := tinfo["targetId"].(string)
			targetType, _ := tinfo["type"].(string)
			if targetID != "" && !sentTargetEval[targetID] && (targetType == "" || targetType == "page") {
				sentTargetEval[targetID] = true
				wrapped, _ := json.Marshal(map[string]any{
					"id":     2,
					"method": "Target.sendMessageToTarget",
					"params": map[string]any{
						"targetId": targetID,
						"message":  string(evalReq),
					},
				})
				_ = sendSocketData(wrapped)
			}
			continue
		}

		fromTarget := false
		if method, _ := rpc["method"].(string); method == "Target.dispatchMessageFromTarget" {
			params, _ := rpc["params"].(map[string]any)
			inner, _ := params["message"].(string)
			if inner == "" {
				continue
			}
			var innerRPC map[string]any
			if err := json.Unmarshal([]byte(inner), &innerRPC); err != nil {
				continue
			}
			rpc = innerRPC
			fromTarget = true
		}

		if idNum, ok := rpc["id"].(float64); !ok || int(idNum) != 1 {
			continue
		}
		// On iOS 16+/26+, an unwrapped Runtime.evaluate sent before Target.targetCreated
		// receives an outer -32601 "'Runtime' domain was not found" error. Ignore it
		// and wait for the Target.dispatchMessageFromTarget response.
		if !fromTarget && rpc["error"] != nil {
			continue
		}
		return rpc, appBundle, nil
	}
}

func parseEvaluateDOMItems(rpc map[string]any) ([]webInspectorDOMItem, error) {
	res, _ := rpc["result"].(map[string]any)
	valObj, _ := res["result"].(map[string]any)
	rawVal := valObj["value"]
	switch x := rawVal.(type) {
	case string:
		var items []webInspectorDOMItem
		if err := json.Unmarshal([]byte(x), &items); err != nil {
			return nil, err
		}
		return items, nil
	case []any:
		b, err := json.Marshal(x)
		if err != nil {
			return nil, err
		}
		var items []webInspectorDOMItem
		if err := json.Unmarshal(b, &items); err != nil {
			return nil, err
		}
		return items, nil
	default:
		return nil, errors.New("webinspectord: unexpected Runtime.evaluate result value")
	}
}
