// Package alsactl reads and writes a sound card's mixer controls through the
// control ioctls of /dev/snd/controlC<n>: what amixer does, in-process, for the
// Echo Dot 2 (its image ships alsa-lib only, no alsa-utils). Nothing here
// links alsa-lib; the Lenovo clock keeps using amixer.
//
// An ioctl number encodes the size of the kernel struct it carries, and the
// kernel takes a mismatched size as an unknown ioctl, so the layouts of
// include/uapi/sound/asound.h (the same since Linux 3.11) are written out here
// by byte offset for the two ABIs clockd is built for: 64-bit (the clock) and
// 32-bit ARM with a 32-bit time_t (the Dot's 3.18 kernel). The numbers follow
// the generic _IOC layout (arm, arm64, x86, riscv), not powerpc, alpha, sparc
// or mips.
package alsactl

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// C long and pointer widths of the build.
const (
	longSize = 4 << (^uintptr(0) >> 63)       // 8 on 64-bit, 4 on 32-bit
	ptrSize  = int(unsafe.Sizeof(uintptr(0))) // 8 on 64-bit, 4 on 32-bit
)

// Byte offsets in the kernel's structs.
const (
	// struct snd_ctl_elem_id
	idSize     = 64
	idNameOff  = 16
	idNameLen  = 44
	idIndexOff = 60

	// struct snd_ctl_elem_info: id, type, access, count, owner, pad,
	// value (128 bytes: integer min/max/step as long, or items, item,
	// name[64]), dimen (8), reserved (56). The same on both ABIs.
	infoSize        = 272
	infoTypeOff     = 64
	infoAccessOff   = 68
	infoCountOff    = 72
	infoOwnerOff    = 76
	infoValueOff    = 80
	infoItemsOff    = infoValueOff
	infoItemOff     = infoValueOff + 4
	infoItemNameOff = infoValueOff + 8
	infoItemNameLen = 64

	// struct snd_ctl_elem_value: id, indirect, pad, the value union (the
	// widest of long value[128], long long value64[64], u32 item[128] and
	// data[512]), then tstamp and reserved filling up to 128: 1224 bytes on
	// 64-bit, 712 on 32-bit.
	valueOff       = 72
	valueUnionSize = max(128*longSize, 512)
	valueSize      = valueOff + valueUnionSize + 128

	// struct snd_ctl_elem_list: offset, space, used, count, pids, reserved[50]
	listSize    = (16 + ptrSize + 50 + ptrSize - 1) / ptrSize * ptrSize // 80 on 64-bit, 72 on 32-bit
	listPidsOff = 16
)

// Value types (SNDRV_CTL_ELEM_TYPE_*).
const (
	TypeBoolean    = 1
	TypeInteger    = 2
	TypeEnumerated = 3
	TypeBytes      = 4
	TypeIEC958     = 5
	TypeInteger64  = 6
)

// Access bits (SNDRV_CTL_ELEM_ACCESS_*).
const (
	AccessRead     = 1 << 0
	AccessWrite    = 1 << 1
	AccessVolatile = 1 << 2
)

// ioctl numbers: _IOC(dir, type, nr, size), dir read = 2, write = 1.
const (
	iocNone  = 0
	iocWrite = 1
	iocRead  = 2

	typeCtl = 'U'
)

func ioc(dir, typ, nr, size int) uintptr {
	return uintptr(dir)<<30 | uintptr(size)<<16 | uintptr(typ)<<8 | uintptr(nr)
}

var (
	iocPVersion  = ioc(iocRead, typeCtl, 0x00, 4)
	iocElemList  = ioc(iocRead|iocWrite, typeCtl, 0x10, listSize)
	iocElemInfo  = ioc(iocRead|iocWrite, typeCtl, 0x11, infoSize)
	iocElemRead  = ioc(iocRead|iocWrite, typeCtl, 0x12, valueSize)
	iocElemWrite = ioc(iocRead|iocWrite, typeCtl, 0x13, valueSize)
)

// ioctl is the one system call the package makes (a test can stand in for the
// kernel).
var ioctl = realIoctl

func realIoctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// Control is one mixer control as the card describes it.
type Control struct {
	Numid          uint32
	Name           string
	Index          uint32
	Type           uint32
	Access         uint32
	Count          uint32
	Owner          int32
	Items          []string // enumerated: the item names
	Min, Max, Step int64    // integer
}

func (c Control) typeName() string {
	switch c.Type {
	case TypeBoolean:
		return "BOOL"
	case TypeInteger:
		return "INT"
	case TypeEnumerated:
		return "ENUM"
	case TypeBytes:
		return "BYTES"
	case TypeIEC958:
		return "IEC958"
	case TypeInteger64:
		return "INT64"
	}
	return fmt.Sprintf("type %d", c.Type)
}

func (c Control) String() string {
	acc := ""
	if c.Access&AccessRead != 0 {
		acc += "r"
	}
	if c.Access&AccessWrite != 0 {
		acc += "w"
	}
	if c.Access&AccessVolatile != 0 {
		acc += "v"
	}
	s := fmt.Sprintf("%3d %-6s %2d %-3s %q", c.Numid, c.typeName(), c.Count, acc, c.Name)
	switch c.Type {
	case TypeInteger, TypeInteger64:
		s += fmt.Sprintf(" range %d..%d step %d", c.Min, c.Max, c.Step)
	case TypeEnumerated:
		s += " items [" + strings.Join(c.Items, "|") + "]"
	}
	if c.Owner > 0 {
		s += fmt.Sprintf(" owner %d", c.Owner)
	}
	return s
}

// Mixer is an open control device.
type Mixer struct {
	f        *os.File
	controls []Control
}

// Open opens the control device of a card and asks its protocol version (the
// one call that proves the node is a control device).
func Open(card int) (*Mixer, error) {
	f, err := os.OpenFile(fmt.Sprintf("/dev/snd/controlC%d", card), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	m := &Mixer{f: f}
	if _, _, _, err := m.Version(); err != nil {
		f.Close()
		return nil, fmt.Errorf("controlC%d: %w", card, err)
	}
	return m, nil
}

func (m *Mixer) Close() error { return m.f.Close() }

// Version is the control protocol the kernel speaks: major, minor, patch.
func (m *Mixer) Version() (major, minor, patch int, err error) {
	var v uint32
	if err := ioctl(m.f.Fd(), iocPVersion, unsafe.Pointer(&v)); err != nil {
		return 0, 0, 0, fmt.Errorf("SNDRV_CTL_IOCTL_PVERSION: %w", err)
	}
	return int(v >> 16), int(v>>8) & 0xff, int(v) & 0xff, nil
}

// Controls lists every control of the card (read once; then cached).
func (m *Mixer) Controls() ([]Control, error) {
	if m.controls != nil {
		return m.controls, nil
	}
	ids, err := m.list()
	if err != nil {
		return nil, err
	}
	cs := make([]Control, 0, len(ids))
	for _, id := range ids {
		c, err := m.info(id)
		if err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	m.controls = cs
	return cs, nil
}

// Find returns the control with that name (the lowest index when a card has
// more than one).
func (m *Mixer) Find(name string) (Control, error) {
	cs, err := m.Controls()
	if err != nil {
		return Control{}, err
	}
	for _, c := range cs {
		if c.Name == name {
			return c, nil
		}
	}
	return Control{}, fmt.Errorf("alsactl: no control named %q", name)
}

type elemID struct {
	numid, iface, device, subdevice uint32
	name                            string
	index                           uint32
}

// list is SNDRV_CTL_IOCTL_ELEM_LIST: every control's id.
func (m *Mixer) list() ([]elemID, error) {
	var buf [listSize]byte
	if err := ioctl(m.f.Fd(), iocElemList, unsafe.Pointer(&buf[0])); err != nil {
		return nil, fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_LIST: %w", err)
	}
	n := int(binary.LittleEndian.Uint32(buf[12:])) // count: all the card has
	ids := make([]elemID, n)
	if n == 0 {
		return ids, nil
	}
	pids := make([][idSize]byte, n)
	var pin runtime.Pinner
	pin.Pin(&pids[0])
	defer pin.Unpin()
	binary.LittleEndian.PutUint32(buf[4:], uint32(n)) // space: how many to copy
	putPtr(buf[listPidsOff:], unsafe.Pointer(&pids[0]))
	if err := ioctl(m.f.Fd(), iocElemList, unsafe.Pointer(&buf[0])); err != nil {
		return nil, fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_LIST: %w", err)
	}
	if used := int(binary.LittleEndian.Uint32(buf[8:])); used != n {
		return nil, fmt.Errorf("alsactl: the card has %d controls but listed %d", n, used)
	}
	for i := range ids {
		p := pids[i][:]
		ids[i] = elemID{
			numid:     binary.LittleEndian.Uint32(p[0:]),
			iface:     binary.LittleEndian.Uint32(p[4:]),
			device:    binary.LittleEndian.Uint32(p[8:]),
			subdevice: binary.LittleEndian.Uint32(p[12:]),
			name:      cstr(p[idNameOff : idNameOff+idNameLen]),
			index:     binary.LittleEndian.Uint32(p[idIndexOff:]),
		}
	}
	return ids, nil
}

func putPtr(b []byte, p unsafe.Pointer) {
	if ptrSize == 8 {
		binary.LittleEndian.PutUint64(b, uint64(uintptr(p)))
		return
	}
	binary.LittleEndian.PutUint32(b, uint32(uintptr(p)))
}

// info is SNDRV_CTL_IOCTL_ELEM_INFO for one id; for an enumerated control the
// item names come back one per call.
func (m *Mixer) info(id elemID) (Control, error) {
	var buf [infoSize]byte
	binary.LittleEndian.PutUint32(buf[0:], id.numid)
	if err := ioctl(m.f.Fd(), iocElemInfo, unsafe.Pointer(&buf[0])); err != nil {
		return Control{}, fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_INFO %d: %w", id.numid, err)
	}
	c := Control{
		Numid:  binary.LittleEndian.Uint32(buf[0:]),
		Name:   cstr(buf[idNameOff : idNameOff+idNameLen]),
		Index:  binary.LittleEndian.Uint32(buf[idIndexOff:]),
		Type:   binary.LittleEndian.Uint32(buf[infoTypeOff:]),
		Access: binary.LittleEndian.Uint32(buf[infoAccessOff:]),
		Count:  binary.LittleEndian.Uint32(buf[infoCountOff:]),
		Owner:  int32(binary.LittleEndian.Uint32(buf[infoOwnerOff:])),
	}
	v := buf[infoValueOff:]
	switch c.Type {
	case TypeInteger, TypeBoolean:
		c.Min, c.Max, c.Step = getSlong(v), getSlong(v[longSize:]), getSlong(v[2*longSize:])
	case TypeInteger64:
		c.Min = int64(binary.LittleEndian.Uint64(v))
		c.Max = int64(binary.LittleEndian.Uint64(v[8:]))
		c.Step = int64(binary.LittleEndian.Uint64(v[16:]))
	case TypeEnumerated:
		items := int(binary.LittleEndian.Uint32(v[infoItemsOff-infoValueOff:]))
		for i := 0; i < items; i++ {
			var q [infoSize]byte
			binary.LittleEndian.PutUint32(q[0:], id.numid)
			binary.LittleEndian.PutUint32(q[infoItemOff:], uint32(i))
			if err := ioctl(m.f.Fd(), iocElemInfo, unsafe.Pointer(&q[0])); err != nil {
				return Control{}, fmt.Errorf("SNDRV_CTL_IOCTL_ELEM_INFO %d item %d: %w", id.numid, i, err)
			}
			c.Items = append(c.Items, cstr(q[infoItemNameOff:infoItemNameOff+infoItemNameLen]))
		}
	}
	return c, nil
}

// getSlong reads a C long at b as signed.
func getSlong(b []byte) int64 {
	if longSize == 8 {
		return int64(binary.LittleEndian.Uint64(b))
	}
	return int64(int32(binary.LittleEndian.Uint32(b)))
}

func putSlong(b []byte, v int64) {
	if longSize == 8 {
		binary.LittleEndian.PutUint64(b, uint64(v))
		return
	}
	binary.LittleEndian.PutUint32(b, uint32(int32(v)))
}

// Get reads an integer, boolean or enumerated control: one value per channel
// (the item number for enumerated controls).
func (m *Mixer) Get(c Control) ([]int64, error) {
	buf, err := m.read(c.Numid)
	if err != nil {
		return nil, err
	}
	v := buf[valueOff:]
	out := make([]int64, c.Count)
	switch c.Type {
	case TypeInteger, TypeBoolean:
		for i := range out {
			out[i] = getSlong(v[i*longSize:])
		}
	case TypeInteger64:
		for i := range out {
			out[i] = int64(binary.LittleEndian.Uint64(v[i*8:]))
		}
	case TypeEnumerated:
		for i := range out {
			out[i] = int64(binary.LittleEndian.Uint32(v[i*4:]))
		}
	default:
		return nil, fmt.Errorf("alsactl: %q is %s, not a value to read as a number", c.Name, c.typeName())
	}
	return out, nil
}

// GetBytes reads a BYTES control.
func (m *Mixer) GetBytes(c Control) ([]byte, error) {
	if c.Type != TypeBytes {
		return nil, fmt.Errorf("alsactl: %q is %s, not a byte control", c.Name, c.typeName())
	}
	buf, err := m.read(c.Numid)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), buf[valueOff:valueOff+int(c.Count)]...), nil
}

func (m *Mixer) read(numid uint32) ([]byte, error) {
	buf := make([]byte, valueSize)
	binary.LittleEndian.PutUint32(buf[0:], numid)
	if err := ioctl(m.f.Fd(), iocElemRead, unsafe.Pointer(&buf[0])); err != nil {
		return nil, fmt.Errorf("alsactl: reading control %d: %w", numid, err)
	}
	return buf, nil
}

// GetInt is the first channel's value of a control by name.
func (m *Mixer) GetInt(name string) (int64, error) {
	c, err := m.Find(name)
	if err != nil {
		return 0, err
	}
	v, err := m.Get(c)
	if err != nil {
		return 0, err
	}
	return v[0], nil
}

// GetEnum is the current item name of an enumerated control (a boolean
// reads back as "On" or "Off").
func (m *Mixer) GetEnum(name string) (string, error) {
	c, err := m.Find(name)
	if err != nil {
		return "", err
	}
	v, err := m.Get(c)
	if err != nil {
		return "", err
	}
	switch c.Type {
	case TypeEnumerated:
		if v[0] < 0 || int(v[0]) >= len(c.Items) {
			return "", fmt.Errorf("alsactl: %q reports item %d, it has %d", name, v[0], len(c.Items))
		}
		return c.Items[v[0]], nil
	case TypeBoolean:
		if v[0] != 0 {
			return "On", nil
		}
		return "Off", nil
	}
	return "", fmt.Errorf("alsactl: %q is %s, not an enumerated control", name, c.typeName())
}

// SetInt writes one integer (or boolean: 0 or 1) to every channel of a
// control.
func (m *Mixer) SetInt(name string, v int64) error {
	c, err := m.Find(name)
	if err != nil {
		return err
	}
	if c.Type != TypeInteger && c.Type != TypeBoolean {
		return fmt.Errorf("alsactl: %q is %s, not an integer control", name, c.typeName())
	}
	if c.Type == TypeInteger && c.Max > c.Min && (v < c.Min || v > c.Max) {
		return fmt.Errorf("alsactl: %q takes %d..%d, not %d", name, c.Min, c.Max, v)
	}
	buf := make([]byte, valueSize)
	binary.LittleEndian.PutUint32(buf[0:], c.Numid)
	for i := uint32(0); i < c.Count; i++ {
		putSlong(buf[valueOff+int(i)*longSize:], v)
	}
	return m.write(c, buf)
}

// SetEnum picks an item of an enumerated control by name ("On" and "Off"
// for a boolean, whatever their case).
func (m *Mixer) SetEnum(name, item string) error {
	c, err := m.Find(name)
	if err != nil {
		return err
	}
	switch c.Type {
	case TypeBoolean:
		switch strings.ToLower(item) {
		case "on":
			return m.SetInt(name, 1)
		case "off":
			return m.SetInt(name, 0)
		}
		return fmt.Errorf("alsactl: %q is a switch: On or Off, not %q", name, item)
	case TypeEnumerated:
		for i, have := range c.Items {
			if strings.EqualFold(have, item) {
				buf := make([]byte, valueSize)
				binary.LittleEndian.PutUint32(buf[0:], c.Numid)
				for k := uint32(0); k < c.Count; k++ {
					binary.LittleEndian.PutUint32(buf[valueOff+int(k)*4:], uint32(i))
				}
				return m.write(c, buf)
			}
		}
		return fmt.Errorf("alsactl: %q has no item %q: %s", name, item, strings.Join(c.Items, ", "))
	}
	return fmt.Errorf("alsactl: %q is %s, not an enumerated control", name, c.typeName())
}

// SetBytes writes a BYTES control (data must have the control's length).
func (m *Mixer) SetBytes(name string, data []byte) error {
	c, err := m.Find(name)
	if err != nil {
		return err
	}
	if c.Type != TypeBytes {
		return fmt.Errorf("alsactl: %q is %s, not a byte control", name, c.typeName())
	}
	if len(data) != int(c.Count) {
		return fmt.Errorf("alsactl: %q takes %d bytes, not %d", name, c.Count, len(data))
	}
	buf := make([]byte, valueSize)
	binary.LittleEndian.PutUint32(buf[0:], c.Numid)
	copy(buf[valueOff:], data)
	return m.write(c, buf)
}

func (m *Mixer) write(c Control, buf []byte) error {
	if err := ioctl(m.f.Fd(), iocElemWrite, unsafe.Pointer(&buf[0])); err != nil {
		return fmt.Errorf("alsactl: writing %q: %w", c.Name, err)
	}
	return nil
}

// cstr is a NUL-terminated string in a fixed field.
func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}
