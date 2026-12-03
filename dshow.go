//go:build windows

package main

// Камеры через DirectShow — так работают виртуальные камеры вроде GoPro Webcam,
// которые не видны в Media Foundation. Захват кадра — через SampleGrabber (qedit.dll).

import (
	"errors"
	"fmt"
	"image"
	"syscall"
	"time"
	"unsafe"
)

var (
	oleaut32      = syscall.NewLazyDLL("oleaut32.dll")
	pVariantClear = oleaut32.NewProc("VariantClear")

	CLSID_SystemDeviceEnum         = guid("62BE5D10-60EB-11d0-BD3B-00A0C911CE86")
	IID_ICreateDevEnum             = guid("29840822-5B84-11D0-BD3B-00A0C911CE86")
	CLSID_VideoInputDeviceCategory = guid("860BB310-5D01-11d0-BD3B-00A0C911CE86")
	IID_IPropertyBag               = guid("55272A00-42CB-11CE-8135-00AA004BB851")
	IID_IBaseFilter                = guid("56a86895-0ad4-11ce-b03a-0020af0ba770")
	CLSID_FilterGraph              = guid("e436ebb3-524f-11ce-9f53-0020af0ba770")
	IID_IGraphBuilder              = guid("56a868a9-0ad4-11ce-b03a-0020af0ba770")
	CLSID_CaptureGraphBuilder2     = guid("BF87B6E1-8C27-11d0-B3F0-00AA003761C5")
	IID_ICaptureGraphBuilder2      = guid("93E5A4E0-2D50-11d2-ABFA-00A0C9C6E38D")
	CLSID_SampleGrabber            = guid("C1F400A0-3F08-11d3-9F0B-006008039E37")
	IID_ISampleGrabber             = guid("6B652FFF-11FE-4fce-92AD-0266B5D7C78F")
	CLSID_NullRenderer             = guid("C1F400A4-3F08-11d3-9F0B-006008039E37")
	IID_IMediaControl              = guid("56a868b1-0ad4-11ce-b03a-0020af0ba770")
	IID_IAMStreamConfig            = guid("C6E13340-30AC-11d0-A18C-00A0C9118956")
	MEDIATYPE_Video                = guid("73646976-0000-0010-8000-00AA00389B71")
	MEDIASUBTYPE_RGB24             = guid("e436eb7d-524f-11ce-9f53-0020af0ba770")
	FORMAT_VideoInfo               = guid("05589f80-c356-11ce-bf01-00aa0055595a")
	PIN_CATEGORY_CAPTURE           = guid("fb6c4281-0353-11d1-905f-0000c0cc16ba")
)

type amMediaType struct {
	Major, Sub          GUID
	FixedSize, Temporal int32
	SampleSize          uint32
	FormatType          GUID
	Unk                 uintptr
	CbFormat            uint32
	PbFormat            uintptr
}

type variant struct {
	VT         uint16
	R1, R2, R3 uint16
	Val        uintptr
	Pad        uintptr
}

func freeMediaType(mt *amMediaType, freeStruct bool) {
	if mt == nil {
		return
	}
	if mt.PbFormat != 0 {
		pCoTaskMemFree.Call(mt.PbFormat)
	}
	release(mt.Unk)
	if freeStruct {
		pCoTaskMemFree.Call(uintptr(unsafe.Pointer(mt)))
	}
}

// dsEach перебирает видеоустройства DirectShow. f возвращает true, чтобы остановиться.
func dsEach(f func(name string, moniker uintptr) bool) error {
	var devEnum uintptr
	r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&CLSID_SystemDeviceEnum)), 0, 1,
		uintptr(unsafe.Pointer(&IID_ICreateDevEnum)), uintptr(unsafe.Pointer(&devEnum)))
	if failed(r) {
		return fmt.Errorf("SystemDeviceEnum 0x%08X", uint32(r))
	}
	defer release(devEnum)
	var en uintptr
	hr := comCall(devEnum, 3, uintptr(unsafe.Pointer(&CLSID_VideoInputDeviceCategory)), uintptr(unsafe.Pointer(&en)), 0)
	if failed(hr) || en == 0 {
		return nil // камер нет
	}
	defer release(en)
	for {
		var mon uintptr
		var got uint32
		if comCall(en, 3, 1, uintptr(unsafe.Pointer(&mon)), uintptr(unsafe.Pointer(&got))) != 0 || got == 0 {
			return nil
		}
		name := ""
		var bag uintptr
		if !failed(comCall(mon, 9, 0, 0, uintptr(unsafe.Pointer(&IID_IPropertyBag)), uintptr(unsafe.Pointer(&bag)))) {
			var v variant
			if !failed(comCall(bag, 3, uintptr(unsafe.Pointer(u16("FriendlyName"))), uintptr(unsafe.Pointer(&v)), 0)) && v.VT == 8 {
				name = wstrAt(v.Val)
			}
			pVariantClear.Call(uintptr(unsafe.Pointer(&v)))
			release(bag)
		}
		stop := f(name, mon)
		release(mon)
		if stop {
			return nil
		}
	}
}

func dsList() []Camera {
	var list []Camera
	dsEach(func(name string, _ uintptr) bool {
		if name != "" {
			list = append(list, Camera{Name: name, Backend: "ds"})
		}
		return false
	})
	return list
}

func dsCreate(clsid, iid *GUID) (uintptr, error) {
	var p uintptr
	r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(clsid)), 0, 1,
		uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&p)))
	if failed(r) {
		return 0, fmt.Errorf("0x%08X", uint32(r))
	}
	return p, nil
}

func dsTakePhotos(name string, o ShotOptions) ([]*image.RGBA, error) {
	var src uintptr
	dsEach(func(n string, mon uintptr) bool {
		if n != name {
			return false
		}
		comCall(mon, 8, 0, 0, uintptr(unsafe.Pointer(&IID_IBaseFilter)), uintptr(unsafe.Pointer(&src)))
		return true
	})
	if src == 0 {
		return nil, ErrNoCamera
	}
	defer release(src)

	graph, err := dsCreate(&CLSID_FilterGraph, &IID_IGraphBuilder)
	if err != nil {
		return nil, fmt.Errorf("FilterGraph %v", err)
	}
	defer release(graph)
	cgb, err := dsCreate(&CLSID_CaptureGraphBuilder2, &IID_ICaptureGraphBuilder2)
	if err != nil {
		return nil, fmt.Errorf("CaptureGraphBuilder2 %v", err)
	}
	defer release(cgb)
	grabF, err := dsCreate(&CLSID_SampleGrabber, &IID_IBaseFilter)
	if err != nil {
		return nil, fmt.Errorf("SampleGrabber (qedit.dll) недоступен %v", err)
	}
	defer release(grabF)
	nullF, err := dsCreate(&CLSID_NullRenderer, &IID_IBaseFilter)
	if err != nil {
		return nil, fmt.Errorf("NullRenderer %v", err)
	}
	defer release(nullF)

	comCall(cgb, 3, graph) // SetFiltergraph
	comCall(graph, 3, src, uintptr(unsafe.Pointer(u16("Camera"))))
	comCall(graph, 3, grabF, uintptr(unsafe.Pointer(u16("Grabber"))))
	comCall(graph, 3, nullF, uintptr(unsafe.Pointer(u16("Null"))))

	// самое большое разрешение не больше Full HD
	var sc uintptr
	if !failed(comCall(cgb, 6, uintptr(unsafe.Pointer(&PIN_CATEGORY_CAPTURE)), uintptr(unsafe.Pointer(&MEDIATYPE_Video)),
		src, uintptr(unsafe.Pointer(&IID_IAMStreamConfig)), uintptr(unsafe.Pointer(&sc)))) && sc != 0 {
		var count, size int32
		comCall(sc, 5, uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&size)))
		caps := make([]byte, 256+int(size))
		best, bestArea := -1, int64(0)
		for i := int32(0); i < count; i++ {
			var mt *amMediaType
			if failed(comCall(sc, 6, uintptr(i), uintptr(unsafe.Pointer(&mt)), uintptr(unsafe.Pointer(&caps[0])))) || mt == nil {
				continue
			}
			if mt.FormatType == FORMAT_VideoInfo && mt.PbFormat != 0 && mt.CbFormat >= 88 {
				w := int64(*(*int32)(unsafe.Pointer(mt.PbFormat + 52)))
				h := int64(*(*int32)(unsafe.Pointer(mt.PbFormat + 56)))
				if h < 0 {
					h = -h
				}
				if w <= 1920 && h <= 1080 && w*h > bestArea {
					best, bestArea = int(i), w*h
				}
			}
			freeMediaType(mt, true)
		}
		if best >= 0 {
			var mt *amMediaType
			if !failed(comCall(sc, 6, uintptr(best), uintptr(unsafe.Pointer(&mt)), uintptr(unsafe.Pointer(&caps[0])))) && mt != nil {
				comCall(sc, 4, uintptr(unsafe.Pointer(mt))) // SetFormat
				freeMediaType(mt, true)
			}
		}
		release(sc)
	}

	var grab uintptr
	if failed(comCall(grabF, 0, uintptr(unsafe.Pointer(&IID_ISampleGrabber)), uintptr(unsafe.Pointer(&grab)))) {
		return nil, errors.New("ISampleGrabber недоступен")
	}
	defer release(grab)
	want := amMediaType{Major: MEDIATYPE_Video, Sub: MEDIASUBTYPE_RGB24, FormatType: FORMAT_VideoInfo}
	comCall(grab, 4, uintptr(unsafe.Pointer(&want))) // SetMediaType
	comCall(grab, 3, 0)                              // SetOneShot(FALSE)
	comCall(grab, 6, 1)                              // SetBufferSamples(TRUE)

	hr := comCall(cgb, 7, uintptr(unsafe.Pointer(&PIN_CATEGORY_CAPTURE)), uintptr(unsafe.Pointer(&MEDIATYPE_Video)),
		src, grabF, nullF)
	if failed(hr) {
		return nil, fmt.Errorf("не удалось подключиться к камере «%s» (занята другой программой?) 0x%08X", name, uint32(hr))
	}

	var w, h int
	var cmt amMediaType
	if !failed(comCall(grab, 5, uintptr(unsafe.Pointer(&cmt)))) {
		if cmt.PbFormat != 0 && cmt.CbFormat >= 88 {
			w = int(*(*int32)(unsafe.Pointer(cmt.PbFormat + 52)))
			h = int(*(*int32)(unsafe.Pointer(cmt.PbFormat + 56)))
		}
		freeMediaType(&cmt, false)
	}
	if w <= 0 || h == 0 {
		return nil, errors.New("не удалось узнать разрешение камеры")
	}
	bottomUp := h > 0
	if h < 0 {
		h = -h
	}

	var mc uintptr
	if failed(comCall(graph, 0, uintptr(unsafe.Pointer(&IID_IMediaControl)), uintptr(unsafe.Pointer(&mc)))) {
		return nil, errors.New("IMediaControl недоступен")
	}
	defer release(mc)
	if failed(comCall(mc, 7)) { // Run
		return nil, fmt.Errorf("камера «%s» не запускается", name)
	}
	defer comCall(mc, 9) // Stop

	stride := (w*3 + 3) &^ 3
	buf := make([]byte, stride*h+4096)
	grabFrame := func() *image.RGBA {
		size := int32(len(buf))
		if failed(comCall(grab, 7, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&buf[0])))) {
			return nil
		}
		if int(size) < stride*h {
			return nil
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			row := y
			if bottomUp {
				row = h - 1 - y
			}
			s := buf[row*stride : row*stride+w*3]
			d := img.Pix[y*img.Stride : y*img.Stride+w*4]
			for x := 0; x < w; x++ {
				d[x*4], d[x*4+1], d[x*4+2], d[x*4+3] = s[x*3+2], s[x*3+1], s[x*3], 255
			}
		}
		return img
	}

	// Ждём живое видео. Пока GoPro не начала трансляцию, GoPro Webcam отдаёт
	// неподвижную заставку, а декодер в первые секунды — сплошной зелёный кадр.
	// Живое видео: в кадре есть детали (не ровная заливка) и кадры чуть меняются
	// — и так несколько раз подряд.
	start := time.Now()
	var prev, last *image.RGBA
	streak := 0
	for time.Since(start) < 30*time.Second {
		time.Sleep(200 * time.Millisecond)
		img := grabFrame()
		if img == nil {
			continue
		}
		if prev != nil {
			d := frameDiff(prev, img)
			if d > 0.15 && d < 60 && looksReal(img) {
				streak++
			} else {
				streak = 0
			}
		}
		prev, last = img, img
		if streak >= 5 {
			break
		}
	}
	if last == nil {
		return nil, fmt.Errorf("камера «%s» не отдаёт кадры. Проверьте, что GoPro включена и GoPro Webcam запущен", name)
	}
	if streak < 5 {
		return nil, fmt.Errorf("«%s» не передаёт видео (только заставка или пустой кадр).\n\nПроверьте: GoPro включена, подключена по USB, в приложении GoPro Webcam статус «Подключено», на экране камеры — «Webcam»", name)
	}
	first := last

	var shots []*image.RGBA
	for i := 0; i < o.Shots; i++ {
		if i > 0 {
			time.Sleep(o.Interval)
		}
		if img := grabFrame(); img != nil {
			shots = append(shots, img)
		}
	}
	if len(shots) == 0 {
		shots = append(shots, first)
	}
	return shots, nil
}

// frameDiff — средняя разница яркости между двумя кадрами (0 = кадры одинаковые).
func frameDiff(a, b *image.RGBA) float64 {
	if len(a.Pix) != len(b.Pix) {
		return 255
	}
	var sum, n float64
	for i := 0; i < len(a.Pix); i += 4 * 61 {
		for k := 0; k < 3; k++ {
			d := float64(a.Pix[i+k]) - float64(b.Pix[i+k])
			if d < 0 {
				d = -d
			}
			sum += d
		}
		n += 3
	}
	return sum / n
}

// looksReal — в кадре есть изображение, а не ровная заливка одним цветом
// (пустой кадр декодера — сплошной зелёный).
func looksReal(img *image.RGBA) bool {
	var sum, sum2, n float64
	var gDom int
	for i := 0; i < len(img.Pix); i += 4 * 53 {
		r, g, b := float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])
		y := 0.299*r + 0.587*g + 0.114*b
		sum += y
		sum2 += y * y
		n++
		if g > r+40 && g > b+40 {
			gDom++
		}
	}
	if n == 0 {
		return false
	}
	mean := sum / n
	std := sum2/n - mean*mean
	if std < 0 {
		std = 0
	}
	if float64(gDom)/n > 0.9 { // почти весь кадр ярко-зелёный
		return false
	}
	return mean > 6 && std > 12*12
}
