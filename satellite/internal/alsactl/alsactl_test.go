package alsactl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"unsafe"
)

// The ioctl numbers carry the struct sizes of the ABI, so they differ between
// the 64-bit clock build and the 32-bit Dot build. Expected values from the C
// macros of include/uapi/sound/asound.h: _IOC(dir, 'U', nr, sizeof(struct)).
func TestIoctlNumbers(t *testing.T) {
	type want struct{ list, read, write uintptr }
	var w want
	switch ptrSize {
	case 8:
		if longSize != 8 || valueSize != 1224 || listSize != 80 || infoSize != 272 {
			t.Fatalf("64-bit layout: long %d value %d list %d info %d", longSize, valueSize, listSize, infoSize)
		}
		// sizeof(struct snd_ctl_elem_list) = 80, snd_ctl_elem_value = 1224
		w = want{0xC0505510, 0xC4C85512, 0xC4C85513}
	case 4:
		if longSize != 4 || valueSize != 712 || listSize != 72 || infoSize != 272 {
			t.Fatalf("32-bit layout: long %d value %d list %d info %d", longSize, valueSize, listSize, infoSize)
		}
		// 32-bit ARM, 32-bit time_t: 72 and 712
		w = want{0xC0485510, 0xC2C85512, 0xC2C85513}
	default:
		t.Fatalf("pointer size %d", ptrSize)
	}
	for _, c := range []struct {
		why       string
		got, want uintptr
	}{
		{"PVERSION", iocPVersion, 0x80045500},
		{"ELEM_LIST", iocElemList, w.list},
		{"ELEM_INFO", iocElemInfo, 0xC1105511},
		{"ELEM_READ", iocElemRead, w.read},
		{"ELEM_WRITE", iocElemWrite, w.write},
	} {
		if c.got != c.want {
			t.Errorf("%s: %#x, want %#x", c.why, c.got, c.want)
		}
	}
	if valueUnionSize != 128*longSize && valueUnionSize != 512 {
		t.Errorf("value union %d", valueUnionSize)
	}
}

// ---- a fake card behind the ioctl call ----

type fakeCard struct {
	controls []Control
	values   map[uint32][]int64
	bytes    map[uint32][]byte
	writes   []string // "name=value" or "name=item"
	listErr  error    // to make ELEM_LIST fail
}

func (k *fakeCard) ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	switch req {
	case iocPVersion:
		*(*uint32)(arg) = 2<<16 | 0<<8 | 7
		return nil
	case iocElemList:
		if k.listErr != nil {
			return k.listErr
		}
		b := unsafe.Slice((*byte)(arg), listSize)
		space := int(binary.LittleEndian.Uint32(b[4:]))
		binary.LittleEndian.PutUint32(b[8:], 0)
		binary.LittleEndian.PutUint32(b[12:], uint32(len(k.controls)))
		if space == 0 || len(k.controls) == 0 {
			return nil
		}
		var raw uintptr
		if ptrSize == 8 {
			raw = uintptr(binary.LittleEndian.Uint64(b[listPidsOff:]))
		} else {
			raw = uintptr(binary.LittleEndian.Uint32(b[listPidsOff:]))
		}
		n := min(space, len(k.controls))
		var ptr *[idSize]byte
		*(*uintptr)(unsafe.Pointer(&ptr)) = raw // the buffer carries the caller's array address
		pids := unsafe.Slice(ptr, n)
		for i, c := range k.controls[:n] {
			e := pids[i][:]
			binary.LittleEndian.PutUint32(e[0:], c.Numid)
			copy(e[idNameOff:], c.Name)
			binary.LittleEndian.PutUint32(e[idIndexOff:], c.Index)
		}
		binary.LittleEndian.PutUint32(b[8:], uint32(n))
		return nil
	case iocElemInfo:
		b := unsafe.Slice((*byte)(arg), infoSize)
		numid := binary.LittleEndian.Uint32(b[0:])
		item := int(binary.LittleEndian.Uint32(b[infoItemOff:]))
		for _, c := range k.controls {
			if c.Numid != numid {
				continue
			}
			clear(b[4:])
			copy(b[idNameOff:], c.Name)
			binary.LittleEndian.PutUint32(b[idIndexOff:], c.Index)
			binary.LittleEndian.PutUint32(b[infoTypeOff:], c.Type)
			binary.LittleEndian.PutUint32(b[infoAccessOff:], c.Access)
			binary.LittleEndian.PutUint32(b[infoCountOff:], c.Count)
			binary.LittleEndian.PutUint32(b[infoOwnerOff:], 0xffffffff)
			v := b[infoValueOff:]
			switch c.Type {
			case TypeInteger, TypeBoolean:
				putSlong(v, c.Min)
				putSlong(v[longSize:], c.Max)
				putSlong(v[2*longSize:], c.Step)
			case TypeEnumerated:
				binary.LittleEndian.PutUint32(v[infoItemsOff-infoValueOff:], uint32(len(c.Items)))
				if item < len(c.Items) {
					copy(v[infoItemNameOff-infoValueOff:], c.Items[item])
				}
			}
			return nil
		}
		return errors.New("no such numid")
	case iocElemRead:
		b := unsafe.Slice((*byte)(arg), valueSize)
		numid := binary.LittleEndian.Uint32(b[0:])
		if d, ok := k.bytes[numid]; ok {
			copy(b[valueOff:], d)
			return nil
		}
		vals, ok := k.values[numid]
		if !ok {
			return errors.New("no such numid")
		}
		var typ uint32
		for _, c := range k.controls {
			if c.Numid == numid {
				typ = c.Type
			}
		}
		for i, v := range vals {
			if typ == TypeEnumerated {
				binary.LittleEndian.PutUint32(b[valueOff+i*4:], uint32(v))
			} else {
				putSlong(b[valueOff+i*longSize:], v)
			}
		}
		return nil
	case iocElemWrite:
		b := unsafe.Slice((*byte)(arg), valueSize)
		numid := binary.LittleEndian.Uint32(b[0:])
		for _, c := range k.controls {
			if c.Numid != numid {
				continue
			}
			switch c.Type {
			case TypeEnumerated, TypeInteger, TypeBoolean:
				var vals []int64
				for i := uint32(0); i < c.Count; i++ {
					if c.Type == TypeEnumerated {
						vals = append(vals, int64(binary.LittleEndian.Uint32(b[valueOff+int(i)*4:])))
					} else {
						vals = append(vals, getSlong(b[valueOff+int(i)*longSize:]))
					}
				}
				k.values[numid] = vals
				k.writes = append(k.writes, fmt.Sprintf("%s=%v", c.Name, vals))
			case TypeBytes:
				d := append([]byte(nil), b[valueOff:valueOff+int(c.Count)]...)
				k.bytes[numid] = d
				k.writes = append(k.writes, c.Name+"="+string(d))
			}
			return nil
		}
		return errors.New("no such numid")
	}
	return errors.New("unknown ioctl")
}

func withFake(t *testing.T, k *fakeCard) *Mixer {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "ctl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	old := ioctl
	ioctl = k.ioctl
	t.Cleanup(func() { ioctl = old })
	m := &Mixer{f: f}
	if ma, mi, p, err := m.Version(); err != nil || ma != 2 || mi != 0 || p != 7 {
		t.Fatalf("version %d.%d.%d %v", ma, mi, p, err)
	}
	return m
}

func TestFakeCard(t *testing.T) {
	k := &fakeCard{values: map[uint32][]int64{
		1: {6, 6}, // HP Driver Gain Volume: two channels
		2: {1},    // a boolean switch, on
		3: {0},    // enumerated, first item
	}, bytes: map[uint32][]byte{}}
	k.controls = []Control{
		{Numid: 1, Name: "HP Driver Gain Volume", Type: TypeInteger, Access: AccessRead | AccessWrite, Count: 2, Min: 0, Max: 35, Step: 1},
		{Numid: 2, Name: "Right Channel Only", Type: TypeBoolean, Access: AccessRead | AccessWrite, Count: 1, Min: 0, Max: 1},
		{Numid: 3, Name: "Audio_DacMux_Setting", Type: TypeEnumerated, Access: AccessRead | AccessWrite, Count: 1, Items: []string{"On", "Off"}},
		{Numid: 4, Name: "biquad coefficients", Type: TypeBytes, Access: AccessRead | AccessWrite, Count: 5},
	}
	m := withFake(t, k)
	defer m.Close()

	cs, err := m.Controls()
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 4 {
		t.Fatalf("%d controls", len(cs))
	}
	for i, c := range cs {
		if c.Numid != uint32(i+1) || c.Owner != -1 {
			t.Errorf("control %d: %+v", i, c)
		}
	}
	if cs[0].Name != "HP Driver Gain Volume" || cs[0].Min != 0 || cs[0].Max != 35 || cs[0].Step != 1 || cs[0].Count != 2 {
		t.Errorf("integer control %+v", cs[0])
	}
	if cs[2].Type != TypeEnumerated || strings.Join(cs[2].Items, ",") != "On,Off" {
		t.Errorf("enumerated control %+v", cs[2])
	}
	if cs[3].Type != TypeBytes || cs[3].Count != 5 {
		t.Errorf("bytes control %+v", cs[3])
	}
	if s := cs[2].String(); !strings.Contains(s, "ENUM") || !strings.Contains(s, "On|Off") {
		t.Errorf("String: %s", s)
	}

	if v, err := m.GetInt("HP Driver Gain Volume"); err != nil || v != 6 {
		t.Errorf("GetInt %d %v", v, err)
	}
	if e, err := m.GetEnum("Right Channel Only"); err != nil || e != "On" {
		t.Errorf("GetEnum bool %q %v", e, err)
	}
	if e, err := m.GetEnum("Audio_DacMux_Setting"); err != nil || e != "On" {
		t.Errorf("GetEnum %q %v", e, err)
	}
	if _, err := m.GetEnum("biquad coefficients"); err == nil {
		t.Errorf("GetEnum on bytes worked")
	}
	if _, err := m.Find("nope"); err == nil {
		t.Errorf("Find of a missing control worked")
	}

	// writes
	if err := m.SetInt("HP Driver Gain Volume", 7); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnum("Right Channel Only", "off"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetEnum("Audio_DacMux_Setting", "OFF"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetBytes("biquad coefficients", []byte{1, 2, 3, 4, 5}); err != nil {
		t.Fatal(err)
	}
	if k.values[1][0] != 7 || k.values[1][1] != 7 {
		t.Errorf("SetInt wrote %v", k.values[1])
	}
	if k.values[2][0] != 0 || k.values[3][0] != 1 {
		t.Errorf("SetEnum wrote %v %v", k.values[2], k.values[3])
	}
	if d, _ := m.GetBytes(k.controls[3]); string(d) != "\x01\x02\x03\x04\x05" {
		t.Errorf("GetBytes %v", d)
	}
	if len(k.writes) != 4 {
		t.Errorf("%d writes: %v", len(k.writes), k.writes)
	}

	// refused writes change nothing
	errs := []error{
		m.SetInt("HP Driver Gain Volume", 36),          // out of range
		m.SetEnum("HP Driver Gain Volume", "On"),       // an enum write on an integer
		m.SetInt("Audio_DacMux_Setting", 1),            // an integer write on an enum
		m.SetEnum("Audio_DacMux_Setting", "Sideways"),  // no such item
		m.SetBytes("biquad coefficients", []byte{1}),   // wrong length
		m.SetBytes("HP Driver Gain Volume", []byte{1}), // bytes on an integer
		m.SetInt("nope", 1),                            // no such control
	}
	for i, err := range errs {
		if err == nil {
			t.Errorf("write %d was accepted", i)
		}
	}
	if k.values[1][0] != 7 || len(k.writes) != 4 {
		t.Errorf("a refused write went through: %v %v", k.values[1], k.writes)
	}
}

func TestFakeCardErrors(t *testing.T) {
	k := &fakeCard{listErr: errors.New("not a tty")}
	m := withFake(t, k)
	defer m.Close()
	if _, err := m.Controls(); err == nil || !strings.Contains(err.Error(), "ELEM_LIST") {
		t.Errorf("list error: %v", err)
	}
	k.listErr = nil
	k.controls = []Control{{Numid: 5, Name: "x", Type: TypeInteger, Count: 1}}
	if _, err := m.Find("x"); err != nil {
		t.Fatal(err)
	}
	// a value the card does not have: the read fails with the numid in the message
	if _, err := m.GetInt("x"); err == nil || !strings.Contains(err.Error(), "control 5") {
		t.Errorf("read error: %v", err)
	}
}

// TestOnCard runs against a real card when ALSACTL_CARD names one. It reads
// every control and writes back, unchanged, the ones clockd's Dot path owns
// (the speaker route): other controls can act on a write even when the value
// does not change, and are only read here.
func TestOnCard(t *testing.T) {
	card := os.Getenv("ALSACTL_CARD")
	if card == "" {
		t.Skip("set ALSACTL_CARD=<n> to probe a sound card")
	}
	m, err := Open(0)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ma, mi, p, _ := m.Version()
	t.Logf("control protocol %d.%d.%d", ma, mi, p)
	cs, err := m.Controls()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		t.Log(c.String())
	}
	if len(cs) == 0 {
		t.Fatal("no controls")
	}
	written := 0
	for _, name := range []string{"Ext_Speaker_Amp_Switch", "Right Channel Only", "Audio_DacMux_Setting", "Ignore Ramp Up", "HP Driver Gain Volume"} {
		c, err := m.Find(name)
		if err != nil {
			t.Log(err)
			continue
		}
		switch c.Type {
		case TypeInteger, TypeBoolean:
			v, err := m.Get(c)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.SetInt(name, v[0]); err != nil {
				t.Fatal(err)
			}
		case TypeEnumerated:
			e, err := m.GetEnum(name)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.SetEnum(name, e); err != nil {
				t.Fatal(err)
			}
		default:
			continue
		}
		written++
	}
	t.Logf("%d controls, %d written back unchanged", len(cs), written)
}
