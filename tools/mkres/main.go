// mkres рисует иконку программы и упаковывает иконку + манифест
// в rsrc_windows_amd64.syso (ресурсы Windows для компоновщика Go).
// Запуск: go run ./tools/mkres
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="1.0.0.0" processorArchitecture="amd64" name="Kharakh" type="win32"/>
  <description>Kharakh</description>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings><dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true</dpiAware></windowsSettings>
  </application>
</assembly>
`

// ---------- рисование иконки ----------

type layer struct {
	in  func(u, v float64) bool
	col color.NRGBA
}

func drawIcon(size int) *image.NRGBA {
	// миндалевидный глаз = пересечение двух кругов
	a, h := 0.40, 0.25
	R := (a*a + h*h) / (2 * h)
	eye := func(u, v float64) bool {
		d1 := math.Hypot(u-0.5, v-(0.5+(R-h)))
		d2 := math.Hypot(u-0.5, v-(0.5-(R-h)))
		return d1 <= R && d2 <= R
	}
	circle := func(cx, cy, r float64) func(u, v float64) bool {
		return func(u, v float64) bool { return math.Hypot(u-cx, v-cy) <= r }
	}
	rrect := func(u, v float64) bool {
		m, rad := 0.03, 0.20
		x := math.Max(math.Max(m+rad-u, u-(1-m-rad)), 0)
		y := math.Max(math.Max(m+rad-v, v-(1-m-rad)), 0)
		if u < m || u > 1-m || v < m || v > 1-m {
			return false
		}
		return math.Hypot(x, y) <= rad
	}
	and := func(f, g func(u, v float64) bool) func(u, v float64) bool {
		return func(u, v float64) bool { return f(u, v) && g(u, v) }
	}
	layers := []layer{
		{rrect, color.NRGBA{0x1E, 0x2A, 0x3A, 255}},
		{eye, color.NRGBA{0xF4, 0xF6, 0xF8, 255}},
		{and(eye, circle(0.5, 0.5, 0.175)), color.NRGBA{0xF5, 0xB8, 0x00, 255}},
		{and(eye, circle(0.5, 0.5, 0.08)), color.NRGBA{0x10, 0x18, 0x20, 255}},
		{circle(0.555, 0.445, 0.035), color.NRGBA{255, 255, 255, 255}},
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const ss = 5
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, al float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					u := (float64(x) + (float64(sx)+0.5)/ss) / float64(size)
					v := (float64(y) + (float64(sy)+0.5)/ss) / float64(size)
					var cr, cg, cb, ca float64
					for _, l := range layers {
						if l.in(u, v) {
							cr, cg, cb, ca = float64(l.col.R), float64(l.col.G), float64(l.col.B), 1
						}
					}
					r += cr * ca
					g += cg * ca
					b += cb * ca
					al += ca
				}
			}
			n := float64(ss * ss)
			px := color.NRGBA{}
			if al > 0 {
				px = color.NRGBA{uint8(r / al), uint8(g / al), uint8(b / al), uint8(255 * al / n)}
			}
			img.SetNRGBA(x, y, px)
		}
	}
	return img
}

func dib(img *image.NRGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	maskRow := ((w + 31) / 32) * 4
	var b bytes.Buffer
	hdr := []uint32{40, uint32(w), uint32(h * 2)}
	for _, v := range hdr {
		binary.Write(&b, binary.LittleEndian, v)
	}
	binary.Write(&b, binary.LittleEndian, uint16(1))
	binary.Write(&b, binary.LittleEndian, uint16(32))
	binary.Write(&b, binary.LittleEndian, uint32(0))
	binary.Write(&b, binary.LittleEndian, uint32(w*h*4+maskRow*h))
	for i := 0; i < 4; i++ {
		binary.Write(&b, binary.LittleEndian, uint32(0))
	}
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	b.Write(make([]byte, maskRow*h))
	return b.Bytes()
}

// ---------- COFF .syso ----------

type res struct {
	typ, id uint16
	data    []byte
}

func buildSyso(items []res) []byte {
	sort.Slice(items, func(i, j int) bool {
		if items[i].typ != items[j].typ {
			return items[i].typ < items[j].typ
		}
		return items[i].id < items[j].id
	})
	var types []uint16
	byType := map[uint16][]int{}
	for i, r := range items {
		if _, ok := byType[r.typ]; !ok {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], i)
	}
	off := 16 + 8*len(types)
	typeDirOff := map[uint16]int{}
	for _, t := range types {
		typeDirOff[t] = off
		off += 16 + 8*len(byType[t])
	}
	langDirOff := make([]int, len(items))
	for _, t := range types {
		for _, i := range byType[t] {
			langDirOff[i] = off
			off += 16 + 8
		}
	}
	dataEntOff := make([]int, len(items))
	for _, t := range types {
		for _, i := range byType[t] {
			dataEntOff[i] = off
			off += 16
		}
	}
	dataOff := make([]int, len(items))
	for _, t := range types {
		for _, i := range byType[t] {
			off = (off + 7) &^ 7
			dataOff[i] = off
			off += len(items[i].data)
		}
	}
	raw := make([]byte, (off+7)&^7)
	le := binary.LittleEndian
	dirHdr := func(at, nIDs int) { le.PutUint16(raw[at+14:], uint16(nIDs)) }
	dirHdr(0, len(types))
	for k, t := range types {
		e := 16 + 8*k
		le.PutUint32(raw[e:], uint32(t))
		le.PutUint32(raw[e+4:], uint32(typeDirOff[t])|0x80000000)
		dirHdr(typeDirOff[t], len(byType[t]))
		for n, i := range byType[t] {
			e := typeDirOff[t] + 16 + 8*n
			le.PutUint32(raw[e:], uint32(items[i].id))
			le.PutUint32(raw[e+4:], uint32(langDirOff[i])|0x80000000)
			dirHdr(langDirOff[i], 1)
			le.PutUint32(raw[langDirOff[i]+16:], 0x0409)
			le.PutUint32(raw[langDirOff[i]+20:], uint32(dataEntOff[i]))
			le.PutUint32(raw[dataEntOff[i]:], uint32(dataOff[i])) // + RVA секции (релокация)
			le.PutUint32(raw[dataEntOff[i]+4:], uint32(len(items[i].data)))
			copy(raw[dataOff[i]:], items[i].data)
		}
	}

	var f bytes.Buffer
	nrel := len(items)
	symOff := 20 + 40 + len(raw) + 10*nrel
	binary.Write(&f, le, uint16(0x8664))
	binary.Write(&f, le, uint16(1))
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, uint32(symOff))
	binary.Write(&f, le, uint32(1))
	binary.Write(&f, le, uint16(0))
	binary.Write(&f, le, uint16(0))
	f.Write([]byte(".rsrc\x00\x00\x00"))
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, uint32(len(raw)))
	binary.Write(&f, le, uint32(60))
	binary.Write(&f, le, uint32(60+len(raw)))
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, uint16(nrel))
	binary.Write(&f, le, uint16(0))
	binary.Write(&f, le, uint32(0x40000040))
	f.Write(raw)
	for _, t := range types {
		for _, i := range byType[t] {
			binary.Write(&f, le, uint32(dataEntOff[i]))
			binary.Write(&f, le, uint32(0))
			binary.Write(&f, le, uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
		}
	}
	f.Write([]byte(".rsrc\x00\x00\x00"))
	binary.Write(&f, le, uint32(0))
	binary.Write(&f, le, int16(1))
	binary.Write(&f, le, uint16(0))
	f.WriteByte(3)
	f.WriteByte(0)
	binary.Write(&f, le, uint32(4))
	return f.Bytes()
}

// ---------- VERSIONINFO (свойства файла: название, версия, описание) ----------

func w16(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2+2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	return b
}

func pad4(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func vnode(key string, value []byte, valueLen uint16, text bool, children ...[]byte) []byte {
	b := make([]byte, 6)
	b = append(b, w16(key)...)
	b = pad4(b)
	b = append(b, value...)
	for _, c := range children {
		b = pad4(b)
		b = append(b, c...)
	}
	binary.LittleEndian.PutUint16(b[0:], uint16(len(b)))
	binary.LittleEndian.PutUint16(b[2:], valueLen)
	if text {
		binary.LittleEndian.PutUint16(b[4:], 1)
	}
	return b
}

func versionInfo(ver string) []byte {
	p := strings.Split(ver, ".")
	n := [4]uint32{}
	for i := 0; i < len(p) && i < 4; i++ {
		v, _ := strconv.Atoi(p[i])
		n[i] = uint32(v)
	}
	ms, ls := n[0]<<16|n[1], n[2]<<16|n[3]
	fixed := new(bytes.Buffer)
	for _, v := range []uint32{0xFEEF04BD, 0x00010000, ms, ls, ms, ls, 0x3F, 0, 0x40004, 1, 0, 0, 0} {
		binary.Write(fixed, binary.LittleEndian, v)
	}
	str := func(k, v string) []byte {
		val := w16(v)
		return vnode(k, val, uint16(len(val)/2), true)
	}
	full := ver + ".0"
	table := vnode("041904B0", nil, 0, true,
		str("CompanyName", "Kharakh"),
		str("FileDescription", "Харах — фото при попытке входа в компьютер"),
		str("FileVersion", full),
		str("InternalName", "Kharakh"),
		str("LegalCopyright", "© 2026 Kharakh. Открытый исходный код: github.com/Udjuor/kharakh"),
		str("OriginalFilename", "Kharakh.exe"),
		str("ProductName", "Харах"),
		str("ProductVersion", full),
	)
	sfi := vnode("StringFileInfo", nil, 0, true, table)
	tr := []byte{0x19, 0x04, 0xB0, 0x04}
	vfi := vnode("VarFileInfo", nil, 0, true, vnode("Translation", tr, 4, false))
	return vnode("VS_VERSION_INFO", fixed.Bytes(), 52, false, sfi, vfi)
}

func appVersion() string {
	b, _ := os.ReadFile("install.go")
	m := regexp.MustCompile(`appVersion\s*=\s*"([^"]+)"`).FindSubmatch(b)
	if m == nil {
		return "1.0.0"
	}
	return string(m[1])
}

func main() {
	var items []res
	items = append(items, res{16, 1, versionInfo(appVersion())})
	var grp bytes.Buffer
	sizes := []int{256, 48, 32, 16}
	binary.Write(&grp, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	for k, sz := range sizes {
		img := drawIcon(sz)
		var data []byte
		if sz == 256 {
			var pb bytes.Buffer
			png.Encode(&pb, img)
			data = pb.Bytes()
			os.WriteFile("icon256.png", data, 0644)
		} else {
			data = dib(img)
		}
		id := uint16(k + 1)
		items = append(items, res{3, id, data})
		wb := byte(sz)
		if sz == 256 {
			wb = 0
		}
		grp.Write([]byte{wb, wb, 0, 0})
		binary.Write(&grp, binary.LittleEndian, uint16(1))
		binary.Write(&grp, binary.LittleEndian, uint16(32))
		binary.Write(&grp, binary.LittleEndian, uint32(len(data)))
		binary.Write(&grp, binary.LittleEndian, id)
	}
	items = append(items, res{14, 1, grp.Bytes()})
	items = append(items, res{24, 1, []byte(manifest)})
	os.WriteFile("rsrc_windows_amd64.syso", buildSyso(items), 0644)
}
