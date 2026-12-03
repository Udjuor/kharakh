//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"time"
)

type Config struct {
	CameraName string `json:"camera_name"`
	CameraLink string `json:"camera_link"`
	Fallback   bool   `json:"fallback_any_camera"`
	Shots      int    `json:"shots"`
	IntervalMs int    `json:"interval_ms"`
	PhotoDir   string `json:"photo_dir"`
	OnUnlock   bool   `json:"on_unlock"`
	Enabled    bool   `json:"enabled"`
}

func dataDir() string    { return filepath.Join(os.Getenv("ProgramData"), "Kharakh") }
func configPath() string { return filepath.Join(dataDir(), "config.json") }
func installDir() string { return filepath.Join(os.Getenv("ProgramFiles"), "Kharakh") }
func installedExe() string {
	return filepath.Join(installDir(), "Kharakh.exe")
}

func defaultConfig() Config {
	pics := knownFolder(&FOLDERID_Pictures)
	if pics == "" {
		pics = filepath.Join(os.Getenv("USERPROFILE"), "Pictures")
	}
	return Config{Fallback: true, Shots: 3, IntervalMs: 700, Enabled: true,
		PhotoDir: filepath.Join(pics, "Kharakh")}
}

func loadConfig() (Config, bool) {
	c := defaultConfig()
	b, err := os.ReadFile(configPath())
	if err != nil {
		return c, false
	}
	json.Unmarshal(b, &c)
	if c.Shots < 1 {
		c.Shots = 1
	}
	return c, true
}

func saveConfig(c Config) error {
	os.MkdirAll(dataDir(), 0755)
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(configPath(), b, 0644)
}

// ---------- режим съёмки (запускает Планировщик заданий) ----------

type eventInfo struct {
	Time      string   `json:"time"`
	Kind      string   `json:"kind"`
	EventID   string   `json:"event_id"`
	User      string   `json:"attempted_user"`
	Domain    string   `json:"domain"`
	LogonType string   `json:"logon_type"`
	Status    string   `json:"status"`
	SubStatus string   `json:"substatus"`
	Camera    string   `json:"camera"`
	Photos    []string `json:"photos"`
	Error     string   `json:"error,omitempty"`
}

func argValue(args []string, name string) string {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

func captureMode(args []string) int {
	cfg, _ := loadConfig()
	os.MkdirAll(cfg.PhotoDir, 0755)
	now := time.Now()
	ev := argValue(args, "--event")
	kind := "FAILED"
	if ev == "4624" {
		kind = "UNLOCK"
	} else if ev == "" {
		kind = "TEST"
	}
	info := eventInfo{
		Time: now.Format("2006-01-02 15:04:05"), Kind: kind, EventID: ev,
		User: argValue(args, "--user"), Domain: argValue(args, "--domain"),
		LogonType: argValue(args, "--logontype"), Status: argValue(args, "--status"),
		SubStatus: argValue(args, "--substatus"),
	}
	files, cam, err := shootAndSave(cfg, now, kind)
	info.Camera, info.Photos = cam, files
	if err != nil {
		info.Error = err.Error()
	}
	tag := now.Format("2006-01-02_15-04-05")
	b, _ := json.MarshalIndent(info, "", "  ")
	os.WriteFile(filepath.Join(cfg.PhotoDir, tag+"_"+kind+".json"), b, 0644)
	logLine(cfg, fmt.Sprintf("%s user=%q camera=%q photos=%d err=%v", kind, info.User, cam, len(files), err))
	if err != nil {
		return 1
	}
	return 0
}

func shootAndSave(cfg Config, now time.Time, kind string) (files []string, cam string, err error) {
	var shots []*image.RGBA
	opts := ShotOptions{
		Want:     Camera{Name: cfg.CameraName, Link: cfg.CameraLink},
		Fallback: cfg.Fallback, Shots: cfg.Shots,
		Interval: time.Duration(cfg.IntervalMs) * time.Millisecond,
	}
	type result struct {
		shots []*image.RGBA
		cam   string
		err   error
	}
	for attempt := 0; attempt < 2; attempt++ {
		ch := make(chan result, 1)
		go withCOM(COINIT_APARTMENTTHREADED, func() {
			sh, c, e := TakePhotos(opts)
			ch <- result{sh, c, e}
		})
		select {
		case r := <-ch:
			shots, cam, err = r.shots, r.cam, r.err
		case <-time.After(25 * time.Second):
			return nil, cam, fmt.Errorf("камера не отвечает. Проверьте, что GoPro включена и приложение GoPro Webcam запущено")
		}
		if err == nil || err == ErrNoCamera || err == ErrCameraDenied {
			break
		}
		time.Sleep(1500 * time.Millisecond)
	}
	if err != nil {
		return nil, cam, err
	}
	os.MkdirAll(cfg.PhotoDir, 0755)
	tag := now.Format("2006-01-02_15-04-05")
	stamp := now.Format("02.01.2006 15:04:05")
	for i, img := range shots {
		drawStamp(img, stamp)
		name := fmt.Sprintf("%s_%s_%d.jpg", tag, kind, i+1)
		f, e := os.Create(filepath.Join(cfg.PhotoDir, name))
		if e != nil {
			return files, cam, e
		}
		jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
		f.Close()
		files = append(files, name)
	}
	return files, cam, nil
}

func logLine(cfg Config, s string) {
	f, err := os.OpenFile(filepath.Join(cfg.PhotoDir, "kharakh.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %s\r\n", time.Now().Format("2006-01-02 15:04:05"), s)
}

// ---------- штамп даты на фото (встроенный шрифт 5x7) ----------

var font5x7 = map[rune][7]string{
	'0': {"01110", "10001", "10011", "10101", "11001", "10001", "01110"},
	'1': {"00100", "01100", "00100", "00100", "00100", "00100", "01110"},
	'2': {"01110", "10001", "00001", "00010", "00100", "01000", "11111"},
	'3': {"11111", "00010", "00100", "00010", "00001", "10001", "01110"},
	'4': {"00010", "00110", "01010", "10010", "11111", "00010", "00010"},
	'5': {"11111", "10000", "11110", "00001", "00001", "10001", "01110"},
	'6': {"00110", "01000", "10000", "11110", "10001", "10001", "01110"},
	'7': {"11111", "00001", "00010", "00100", "01000", "01000", "01000"},
	'8': {"01110", "10001", "10001", "01110", "10001", "10001", "01110"},
	'9': {"01110", "10001", "10001", "01111", "00001", "00010", "01100"},
	'.': {"00000", "00000", "00000", "00000", "00000", "01100", "01100"},
	':': {"00000", "01100", "01100", "00000", "01100", "01100", "00000"},
	' ': {"00000", "00000", "00000", "00000", "00000", "00000", "00000"},
}

func drawStamp(img *image.RGBA, text string) {
	b := img.Bounds()
	sc := b.Dx() / 320
	if sc < 2 {
		sc = 2
	}
	x0, y0 := sc*4, b.Dy()-sc*12
	put := func(px, py int, c color.RGBA) {
		for dy := 0; dy < sc; dy++ {
			for dx := 0; dx < sc; dx++ {
				x, y := px+dx, py+dy
				if image.Pt(x, y).In(b) {
					img.SetRGBA(x, y, c)
				}
			}
		}
	}
	for pass := 0; pass < 2; pass++ {
		x := x0
		for _, ch := range text {
			g := font5x7[ch]
			for r := 0; r < 7; r++ {
				for c := 0; c < 5; c++ {
					if g[r][c] != '1' {
						continue
					}
					px, py := x+c*sc, y0+r*sc
					if pass == 0 { // чёрная обводка
						for _, d := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
							put(px+d[0]*sc/2, py+d[1]*sc/2, color.RGBA{0, 0, 0, 255})
						}
					} else {
						put(px, py, color.RGBA{255, 220, 0, 255})
					}
				}
			}
			x += 6 * sc
		}
	}
}
