//go:build windows

package main

// Работа с камерой через Windows Media Foundation (встроено в Windows 10/11,
// никаких драйверов и библиотек ставить не нужно).

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"time"
	"unsafe"
)

var (
	pMFStartup           = mfplat.NewProc("MFStartup")
	pMFShutdown          = mfplat.NewProc("MFShutdown")
	pMFCreateAttributes  = mfplat.NewProc("MFCreateAttributes")
	pMFCreateMediaType   = mfplat.NewProc("MFCreateMediaType")
	pMFEnumDeviceSources = mfdll.NewProc("MFEnumDeviceSources")
	pMFCreateReader      = mfreadwrite.NewProc("MFCreateSourceReaderFromMediaSource")

	MF_DEVSOURCE_ATTRIBUTE_SOURCE_TYPE             = guid("c60ac5fe-252a-478f-a0ef-bc8fa5f7cad3")
	MF_DEVSOURCE_ATTRIBUTE_SOURCE_TYPE_VIDCAP_GUID = guid("8ac3587a-4ae7-42d8-99e0-0a6013eef90f")
	MF_DEVSOURCE_ATTRIBUTE_FRIENDLY_NAME           = guid("60d0e559-52f8-4fa2-bbce-acdb34a8ec01")
	MF_DEVSOURCE_ATTRIBUTE_VIDCAP_SYMBOLIC_LINK    = guid("58f0aad8-22bf-4f8a-bb3d-d2c4978c6e2f")
	IID_IMFMediaSource                             = guid("279a808d-aec7-40c8-9c6b-a6b492c78a66")
	MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING       = guid("fb394f3d-ccf1-42ee-bbb3-f9b845d5681d")
	MF_MT_MAJOR_TYPE                               = guid("48eba18e-f8c9-4687-bf11-0a74c9f96a8f")
	MF_MT_SUBTYPE                                  = guid("f7e34c9a-42e8-4714-b74b-cb29d72c35e5")
	MF_MT_FRAME_SIZE                               = guid("1652c33d-d6b2-4012-b834-72030849a37d")
	MF_MT_DEFAULT_STRIDE                           = guid("644b4e48-1e02-4516-b0eb-c01ca9d49ac6")
	MFMediaType_Video                              = guid("73646976-0000-0010-8000-00AA00389B71")
	MFVideoFormat_RGB32                            = guid("00000016-0000-0010-8000-00AA00389B71")
)

const (
	firstVideoStream = 0xFFFFFFFC
	// номера методов в таблицах COM-интерфейсов
	attrGetUINT32          = 7
	attrGetUINT64          = 8
	attrGetAllocatedString = 13
	attrSetUINT32          = 21
	attrSetGUID            = 24
	actActivateObject      = 33
	actShutdownObject      = 34
	rdGetNativeMediaType   = 5
	rdGetCurrentMediaType  = 6
	rdSetCurrentMediaType  = 7
	rdReadSample           = 9
	smpConvertToContiguous = 41
	bufLock                = 3
	bufUnlock              = 4
	srcShutdown            = 12

	E_ACCESSDENIED = 0x80070005
)

var ErrNoCamera = errors.New("камера не найдена")
var ErrCameraDenied = errors.New("Windows запретил доступ к камере")

type Camera struct {
	Name    string
	Link    string
	Backend string // "mf" — Media Foundation, "ds" — DirectShow (GoPro Webcam и др.)
}

func mfStart() { pMFStartup.Call(0x00020070, 0) }
func mfStop()  { pMFShutdown.Call() }

func enumActivates() (arr uintptr, n uint32, err error) {
	var attr uintptr
	r, _, _ := pMFCreateAttributes.Call(uintptr(unsafe.Pointer(&attr)), 1)
	if failed(r) {
		return 0, 0, fmt.Errorf("MFCreateAttributes 0x%08X", uint32(r))
	}
	defer release(attr)
	comCall(attr, attrSetGUID, uintptr(unsafe.Pointer(&MF_DEVSOURCE_ATTRIBUTE_SOURCE_TYPE)),
		uintptr(unsafe.Pointer(&MF_DEVSOURCE_ATTRIBUTE_SOURCE_TYPE_VIDCAP_GUID)))
	r, _, _ = pMFEnumDeviceSources.Call(attr, uintptr(unsafe.Pointer(&arr)), uintptr(unsafe.Pointer(&n)))
	if failed(r) {
		return 0, 0, fmt.Errorf("MFEnumDeviceSources 0x%08X", uint32(r))
	}
	return arr, n, nil
}

func activateAt(arr uintptr, i uint32) uintptr {
	return *(*uintptr)(unsafe.Pointer(arr + uintptr(i)*unsafe.Sizeof(uintptr(0))))
}

func attrString(obj uintptr, key *GUID) string {
	var p uintptr
	var l uint32
	if failed(comCall(obj, attrGetAllocatedString, uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&l)))) {
		return ""
	}
	s := wstrAt(p)
	pCoTaskMemFree.Call(p)
	return s
}

func freeActivates(arr uintptr, n uint32) {
	for i := uint32(0); i < n; i++ {
		release(activateAt(arr, i))
	}
	if arr != 0 {
		pCoTaskMemFree.Call(arr)
	}
}

// ListCameras возвращает все камеры: Media Foundation + DirectShow. Вызывать внутри withCOM.
func ListCameras() ([]Camera, error) {
	list := mfList()
	seen := map[string]bool{}
	for _, c := range list {
		seen[c.Name] = true
	}
	for _, c := range dsList() {
		if !seen[c.Name] {
			list = append(list, c)
			seen[c.Name] = true
		}
	}
	return list, nil
}

func mfList() []Camera {
	mfStart()
	defer mfStop()
	arr, n, err := enumActivates()
	if err != nil {
		return nil
	}
	defer freeActivates(arr, n)
	var list []Camera
	for i := uint32(0); i < n; i++ {
		a := activateAt(arr, i)
		list = append(list, Camera{
			Name:    attrString(a, &MF_DEVSOURCE_ATTRIBUTE_FRIENDLY_NAME),
			Link:    attrString(a, &MF_DEVSOURCE_ATTRIBUTE_VIDCAP_SYMBOLIC_LINK),
			Backend: "mf",
		})
	}
	return list
}

// TakePhotos выбирает камеру и снимает серию кадров. Вызывать внутри withCOM.
func TakePhotos(o ShotOptions) ([]*image.RGBA, string, error) {
	list, _ := ListCameras()
	idx := pickCamera(list, o.Want, o.Fallback)
	if idx < 0 {
		return nil, "", ErrNoCamera
	}
	c := list[idx]
	if c.Backend == "ds" {
		shots, err := dsTakePhotos(c.Name, o)
		return shots, c.Name, err
	}
	o.Want, o.Fallback = c, false
	return mfTakePhotos(o)
}

func isGoPro(name string) bool { return strings.Contains(strings.ToLower(name), "gopro") }

// pickCamera: сначала точное совпадение, потом по имени, потом любая GoPro, потом любая камера.
func pickCamera(list []Camera, want Camera, fallback bool) int {
	for i, c := range list {
		if want.Link != "" && strings.EqualFold(c.Link, want.Link) {
			return i
		}
	}
	for i, c := range list {
		if want.Name != "" && c.Name == want.Name {
			return i
		}
	}
	for i, c := range list {
		if isGoPro(c.Name) {
			return i
		}
	}
	if fallback && len(list) > 0 {
		return 0
	}
	return -1
}

type ShotOptions struct {
	Want     Camera
	Fallback bool
	Shots    int
	Interval time.Duration
}

// mfTakePhotos снимает через Media Foundation.
func mfTakePhotos(o ShotOptions) ([]*image.RGBA, string, error) {
	mfStart()
	defer mfStop()

	arr, n, err := enumActivates()
	if err != nil {
		return nil, "", err
	}
	defer freeActivates(arr, n)
	var list []Camera
	for i := uint32(0); i < n; i++ {
		a := activateAt(arr, i)
		list = append(list, Camera{
			Name: attrString(a, &MF_DEVSOURCE_ATTRIBUTE_FRIENDLY_NAME),
			Link: attrString(a, &MF_DEVSOURCE_ATTRIBUTE_VIDCAP_SYMBOLIC_LINK),
		})
	}
	idx := pickCamera(list, o.Want, o.Fallback)
	if idx < 0 {
		return nil, "", ErrNoCamera
	}
	act := activateAt(arr, uint32(idx))
	camName := list[idx].Name

	var src uintptr
	hr := comCall(act, actActivateObject, uintptr(unsafe.Pointer(&IID_IMFMediaSource)), uintptr(unsafe.Pointer(&src)))
	if failed(hr) {
		if uint32(hr) == E_ACCESSDENIED {
			return nil, camName, ErrCameraDenied
		}
		return nil, camName, fmt.Errorf("камера «%s» не открылась (занята другой программой?) 0x%08X", camName, uint32(hr))
	}
	defer func() {
		comCall(src, srcShutdown)
		release(src)
		comCall(act, actShutdownObject)
	}()

	var rattr uintptr
	pMFCreateAttributes.Call(uintptr(unsafe.Pointer(&rattr)), 1)
	comCall(rattr, attrSetUINT32, uintptr(unsafe.Pointer(&MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING)), 1)
	var reader uintptr
	r, _, _ := pMFCreateReader.Call(src, rattr, uintptr(unsafe.Pointer(&reader)))
	release(rattr)
	if failed(r) {
		return nil, camName, fmt.Errorf("SourceReader 0x%08X", uint32(r))
	}
	defer release(reader)

	// выбираем самое большое разрешение не больше Full HD
	best, bestArea := -1, uint64(0)
	for i := 0; i < 200; i++ {
		var mt uintptr
		if failed(comCall(reader, rdGetNativeMediaType, firstVideoStream, uintptr(i), uintptr(unsafe.Pointer(&mt)))) {
			break
		}
		var fs uint64
		comCall(mt, attrGetUINT64, uintptr(unsafe.Pointer(&MF_MT_FRAME_SIZE)), uintptr(unsafe.Pointer(&fs)))
		release(mt)
		w, h := fs>>32, fs&0xFFFFFFFF
		area := w * h
		if w <= 1920 && h <= 1080 && area > bestArea {
			best, bestArea = i, area
		}
	}
	if best >= 0 {
		var mt uintptr
		if !failed(comCall(reader, rdGetNativeMediaType, firstVideoStream, uintptr(best), uintptr(unsafe.Pointer(&mt)))) {
			comCall(reader, rdSetCurrentMediaType, firstVideoStream, 0, mt)
			release(mt)
		}
	}

	// просим на выходе RGB32 — Windows сама декодирует MJPEG/NV12
	var out uintptr
	pMFCreateMediaType.Call(uintptr(unsafe.Pointer(&out)))
	comCall(out, attrSetGUID, uintptr(unsafe.Pointer(&MF_MT_MAJOR_TYPE)), uintptr(unsafe.Pointer(&MFMediaType_Video)))
	comCall(out, attrSetGUID, uintptr(unsafe.Pointer(&MF_MT_SUBTYPE)), uintptr(unsafe.Pointer(&MFVideoFormat_RGB32)))
	hr = comCall(reader, rdSetCurrentMediaType, firstVideoStream, 0, out)
	release(out)
	if failed(hr) {
		return nil, camName, fmt.Errorf("формат камеры не поддерживается 0x%08X", uint32(hr))
	}

	var w, h int
	var stride int32
	readType := func() {
		var cur uintptr
		if failed(comCall(reader, rdGetCurrentMediaType, firstVideoStream, uintptr(unsafe.Pointer(&cur)))) {
			return
		}
		var fs uint64
		comCall(cur, attrGetUINT64, uintptr(unsafe.Pointer(&MF_MT_FRAME_SIZE)), uintptr(unsafe.Pointer(&fs)))
		w, h = int(fs>>32), int(fs&0xFFFFFFFF)
		var st uint32
		if failed(comCall(cur, attrGetUINT32, uintptr(unsafe.Pointer(&MF_MT_DEFAULT_STRIDE)), uintptr(unsafe.Pointer(&st)))) {
			stride = int32(w * 4)
		} else {
			stride = int32(st)
		}
		release(cur)
	}
	readType()

	grab := func() (*image.RGBA, error) {
		for tries := 0; tries < 30; tries++ {
			var actual, flags uint32
			var ts int64
			var sample uintptr
			hr := comCall(reader, rdReadSample, firstVideoStream, 0,
				uintptr(unsafe.Pointer(&actual)), uintptr(unsafe.Pointer(&flags)),
				uintptr(unsafe.Pointer(&ts)), uintptr(unsafe.Pointer(&sample)))
			if failed(hr) || flags&1 != 0 {
				return nil, fmt.Errorf("ошибка чтения кадра 0x%08X", uint32(hr))
			}
			if flags&0x20 != 0 { // формат сменился
				readType()
			}
			if flags&2 != 0 {
				return nil, errors.New("поток камеры закончился")
			}
			if sample == 0 {
				continue
			}
			img := sampleToImage(sample, w, h, stride)
			release(sample)
			if img != nil {
				return img, nil
			}
		}
		return nil, errors.New("камера не отдаёт кадры")
	}

	// прогрев: GoPro первые кадры отдаёт чёрными
	deadline := time.Now().Add(8 * time.Second)
	for n := 0; time.Now().Before(deadline); n++ {
		img, err := grab()
		if err != nil {
			return nil, camName, err
		}
		if n >= 10 && brightness(img) > 6 {
			break
		}
	}

	var shots []*image.RGBA
	for i := 0; i < o.Shots; i++ {
		if i > 0 {
			time.Sleep(o.Interval)
			grab() // выбросить кадр из буфера
		}
		img, err := grab()
		if err != nil {
			if len(shots) > 0 {
				break
			}
			return nil, camName, err
		}
		shots = append(shots, img)
	}
	return shots, camName, nil
}

func sampleToImage(sample uintptr, w, h int, stride int32) *image.RGBA {
	if w <= 0 || h <= 0 {
		return nil
	}
	var buf uintptr
	if failed(comCall(sample, smpConvertToContiguous, uintptr(unsafe.Pointer(&buf)))) {
		return nil
	}
	defer release(buf)
	var data uintptr
	var maxLen, curLen uint32
	if failed(comCall(buf, bufLock, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen)))) {
		return nil
	}
	defer comCall(buf, bufUnlock)
	abs := int(stride)
	if abs < 0 {
		abs = -abs
	}
	if abs < w*4 || int(curLen) < abs*h {
		return nil
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(data)), int(curLen))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := y
		if stride < 0 {
			row = h - 1 - y
		}
		s := src[row*abs : row*abs+w*4]
		d := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for x := 0; x < w; x++ {
			d[x*4+0] = s[x*4+2]
			d[x*4+1] = s[x*4+1]
			d[x*4+2] = s[x*4+0]
			d[x*4+3] = 255
		}
	}
	return img
}

func brightness(img *image.RGBA) float64 {
	var sum, n float64
	for i := 0; i < len(img.Pix); i += 4 * 97 {
		sum += float64(img.Pix[i]) + float64(img.Pix[i+1]) + float64(img.Pix[i+2])
		n += 3
	}
	if n == 0 {
		return 0
	}
	return sum / n
}
