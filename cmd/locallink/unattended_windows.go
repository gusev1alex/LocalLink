package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"locallink/internal/transfer"
)

type hostPreferences struct {
	transfer.HostAccess
	Peer       string            `json:"peer"`
	Folder     string            `json:"incoming"`
	Encoder    string            `json:"encoder,omitempty"`
	DXGIOutput uint32            `json:"dxgi_output,omitempty"`
	Display    displayPreference `json:"display,omitempty"`
}

var softwareVideo atomic.Bool
var dxgiOutput atomic.Uint32

const startupName = "LocalLinkTrustedHost"
const startupKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func localC(path string) (string, error) {
	if e := transfer.CheckLocalPath(path); e != nil {
		return "", e
	}
	p, e := filepath.Abs(path)
	if e != nil {
		return "", e
	}
	if !strings.EqualFold(filepath.VolumeName(p), "C:") {
		return "", errors.New("Установка разрешена только на C:")
	}
	// Existing path components may be junctions. Refuse paths redirected off C:.
	nearest := p
	for {
		real, err := filepath.EvalSymlinks(nearest)
		if err == nil {
			if !strings.EqualFold(filepath.VolumeName(real), "C:") {
				return "", errors.New("Папка перенаправлена за пределы C:")
			}
			return p, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(nearest)
		if parent == nearest {
			return "", err
		}
		nearest = parent
	}
}
func cProfilePath() (string, error) {
	dir, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	return localC(filepath.Join(dir, "LocalLink", "trusted-host.json"))
}
func loadPreferences() (*hostPreferences, error) {
	p, e := cProfilePath()
	if e != nil {
		return nil, e
	}
	b, e := os.ReadFile(p)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var v hostPreferences
	if json.Unmarshal(b, &v) != nil {
		return nil, errors.New("Настройки доверенного хоста повреждены.")
	}
	if v.Encoder != "" && v.Encoder != "gpu" && v.Encoder != "cpu" {
		return nil, errors.New("Неизвестный видеокодировщик.")
	}
	if v.DXGIOutput > math.MaxInt32 {
		return nil, errors.New("Некорректный индекс выхода DXGI.")
	}
	if !v.Display.valid() {
		return nil, errors.New("Неизвестный режим выбора дисплея.")
	}
	if !filepath.IsAbs(v.Folder) {
		return nil, errors.New("Папка приёма в профиле должна быть абсолютным путём.")
	}
	v.Folder, e = localC(v.Folder)
	if e != nil {
		return nil, e
	}
	if _, e = v.Policy(); e != nil {
		return nil, e
	}
	return &v, nil
}

func defaultHostPreferences() *hostPreferences {
	dir, _ := os.UserHomeDir()
	standing := false
	return &hostPreferences{
		HostAccess: transfer.HostAccess{Standing: &standing},
		Folder:     filepath.Join(dir, "Downloads"),
	}
}

func startupPath() (string, error) {
	key, _ := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Run`)
	name, _ := syscall.UTF16PtrFromString(startupName)
	var value [32768]uint16
	size := uint32(unsafe.Sizeof(value))
	ret, _, _ := syscall.NewLazyDLL("advapi32.dll").NewProc("RegGetValueW").Call(
		0x80000001, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(name)), 2, 0,
		uintptr(unsafe.Pointer(&value[0])), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(key)
	runtime.KeepAlive(name)
	if ret == 2 {
		return "", nil
	}
	if ret != 0 {
		return "", syscall.Errno(ret)
	}
	return strings.Trim(syscall.UTF16ToString(value[:]), `"`), nil
}
func copyPackage(source, dest string) error {
	source, e := localC(source)
	if e != nil {
		return e
	}
	dest, e = localC(dest)
	if e != nil {
		return e
	}
	f, e := os.Open(source)
	if e != nil {
		return e
	}
	defer f.Close()
	if s, e := f.Stat(); e != nil || !s.Mode().IsRegular() {
		return errors.New("Компонент обновления не является обычным файлом.")
	}
	t, e := os.CreateTemp(filepath.Dir(dest), ".package-")
	if e != nil {
		return e
	}
	defer os.Remove(t.Name())
	_, readErr := io.Copy(t, f)
	syncErr, closeErr := t.Sync(), t.Close()
	if e = errors.Join(readErr, syncErr, closeErr); e != nil {
		return e
	}
	if e = os.Link(t.Name(), dest); errors.Is(e, os.ErrExist) {
		incoming, err := fileDigest(t.Name())
		if err != nil {
			return err
		}
		current, err := fileDigest(dest)
		if err != nil {
			return err
		}
		if incoming != current {
			return errors.New("На месте сборки лежит другой файл; автоматически заменять его нельзя.")
		}
		return nil
	}
	return e
}
func fileDigest(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func setStartup(exe string) error {
	if exe == "" {
		current, err := startupPath()
		if err != nil || current == "" {
			return err
		}
	}
	path, e := localC(filepath.Join(os.Getenv("SystemRoot"), "System32", "reg.exe"))
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if exe != "" {
		cmd = exec.CommandContext(ctx, path, "add", startupKey, "/v", startupName, "/t", "REG_SZ", "/d", `"`+exe+`"`, "/f")
	} else {
		cmd = exec.CommandContext(ctx, path, "delete", startupKey, "/v", startupName, "/f")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if b, e := cmd.CombinedOutput(); e != nil {
		return fmt.Errorf("Автозапуск Windows: %w (%s)", e, strings.TrimSpace(string(b)))
	}
	return nil
}

// Installer-only handoff. A transfer never starts or stops a process.
func closePreviousLocalLink() (string, error) {
	name, _ := syscall.UTF16PtrFromString("LocalLinkV1Window")
	find := user32.NewProc("FindWindowW")
	owner := user32.NewProc("GetWindowThreadProcessId")
	open := kernel32.NewProc("OpenProcess")
	query := kernel32.NewProc("QueryFullProcessImageNameW")
	closeHandle := kernel32.NewProc("CloseHandle")
	wait := kernel32.NewProc("WaitForSingleObject")
	window, _, _ := find.Call(uintptr(unsafe.Pointer(name)), 0)
	if window == 0 {
		return "", nil
	}
	var pid uint32
	owner.Call(window, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || pid == uint32(os.Getpid()) {
		return "", errors.New("Не удалось определить предыдущий LocalLink.")
	}
	handle, _, _ := open.Call(0x101000, 0, uintptr(pid))
	if handle == 0 {
		return "", errors.New("Не удалось открыть предыдущий LocalLink; закрой только его окно.")
	}
	defer closeHandle.Call(handle)
	path := make([]uint16, 32768)
	length := uint32(len(path))
	if ok, _, _ := query.Call(handle, 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&length))); ok == 0 {
		return "", errors.New("Не удалось проверить предыдущую программу.")
	}
	old := syscall.UTF16ToString(path[:length])
	if _, e := localC(old); e != nil {
		return "", e
	}
	if !strings.EqualFold(filepath.Base(old), "LocalLink-Windows-x64.exe") {
		return "", errors.New("Предыдущий LocalLink запущен под другим именем. Закрой его окно и повтори запуск.")
	}
	// Only compatible hosts may accept an atomic idle-only shutdown.
	// Older hosts must be closed manually. Never fall back to WM_CLOSE.
	var result uintptr
	if ok, _, _ := user32.NewProc("SendMessageTimeoutW").Call(window, wmIdleUpdate, 0, 0, 2, 4000, uintptr(unsafe.Pointer(&result))); ok == 0 || result != 1 {
		return "", errors.New("Установка отложена. Заверши сеанс и передачи. Для версии до 0.11.11 закрой старый LocalLink вручную.")
	}
	if ret, _, _ := wait.Call(handle, 5000); ret != 0 {
		return "", errors.New("Предыдущий LocalLink ещё работает. Закрой его окно и повтори запуск.")
	}
	return old, nil
}

func setupTrustedHost(peer string) error {
	return installHost(peer, "", nil)
}

// An update requires an existing verified grant. Never generate or reissue
// credentials or replace the access profile as part of the update.
func installHost(peer, updateRoot string, plan *setupPlan) error {
	updating := updateRoot != ""
	config, e := cProfilePath()
	if e != nil {
		return e
	}
	dev, e := transfer.DeviceForUser()
	if e != nil {
		return e
	}
	original, e := os.Executable()
	if e != nil {
		return e
	}
	var previousStartup string
	requireListeners := true
	if updating {
		prior, err := loadPreferences()
		if err != nil {
			return err
		}
		// First installation may start an empty ordinary UI. Its pairing
		// controls still require explicit trust before any desktop access.
		requireListeners = hasVerifiedAccess(prior, dev)
		if !requireListeners && plan == nil {
			return errors.New("Для обновления нужен активный доверенный хост с сохранённой парой.")
		}
		previousStartup, e = startupPath()
		if e != nil {
			return e
		}
		if previousStartup != "" {
			if _, e = localC(previousStartup); e != nil {
				return e
			}
			if !strings.EqualFold(filepath.Base(previousStartup), "LocalLink-Windows-x64.exe") {
				return errors.New("В автозапуске указана другая программа. Запись оставлена без изменений.")
			}
		}
		original = filepath.Join(updateRoot, "LocalLink-Windows-x64.exe")
	} else if !dev.IsPaired(peer) {
		return errors.New("Этот Mac ещё не сопряжён. Сначала подтверди пару один раз в LocalLink.")
	}
	original, e = localC(original)
	if e != nil {
		return e
	}
	place := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(place) {
		return errors.New("LOCALAPPDATA недоступен.")
	}
	local, e := localC(place)
	if e != nil {
		return e
	}
	tag, e := fileDigest(original)
	if e != nil {
		return e
	}
	location, e := localC(filepath.Join(local, "LocalLink", "host-"+tag[:12]))
	if e != nil {
		return e
	}
	incoming, e := localC(filepath.Join(local, "LocalLink", "Incoming"))
	if e != nil {
		return e
	}
	for _, p := range []string{location, filepath.Join(location, "helpers"), incoming, filepath.Dir(config)} {
		if e = os.MkdirAll(p, 0700); e != nil {
			return e
		}
	}
	target := filepath.Join(location, "LocalLink-Windows-x64.exe")
	if e = copyPackage(original, target); e != nil {
		return e
	}
	for _, name := range []string{"ffmpeg.exe", "locallink-audio.exe"} {
		if e = copyPackage(filepath.Join(filepath.Dir(original), "helpers", name), filepath.Join(location, "helpers", name)); e != nil {
			return e
		}
	}
	var f *os.File
	var old []byte
	var oldErr error
	if updating {
		if e = verifyUpdateFiles(location); e != nil {
			return e
		}
	} else {
		profile := hostPreferences{Peer: peer, Folder: incoming, HostAccess: transfer.HostAccess{Devices: []transfer.DeviceAccess{}}}
		if prior, err := loadPreferences(); err != nil {
			return err
		} else if prior != nil {
			profile = *prior
		}
		b, e := json.MarshalIndent(profile, "", "  ")
		if e != nil {
			return e
		}
		f, e = os.CreateTemp(filepath.Dir(config), ".trusted-host-")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		_, w := f.Write(b)
		if e = errors.Join(w, f.Sync(), f.Close()); e != nil {
			return e
		}
		old, oldErr = os.ReadFile(config)
		if oldErr != nil && !errors.Is(oldErr, os.ErrNotExist) {
			return oldErr
		}
	}
	ready, e := os.CreateTemp(filepath.Dir(config), ".setup-ready-")
	if e != nil {
		return e
	}
	_ = ready.Close()
	defer os.Remove(ready.Name())
	previous, e := closePreviousLocalLink()
	if e != nil {
		return e
	}
	var cmd *exec.Cmd
	committed := false
	changed := false
	defer func() {
		if committed {
			return
		}
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if changed {
			if oldErr == nil {
				_ = os.WriteFile(config, old, 0600)
			} else {
				_ = os.Remove(config)
			}
		}
		if previous != "" {
			restart := exec.Command(previous)
			restart.Dir = filepath.Dir(previous)
			if restart.Start() == nil {
				_ = restart.Process.Release()
			}
		}
	}()
	if !updating {
		if e = os.Rename(f.Name(), config); e != nil {
			return e
		}
		changed = true
	}
	cmd = exec.Command(target)
	cmd.Dir = location
	cmd.Env = append(os.Environ(), "LOCALLINK_SETUP_RESULT="+ready.Name())
	if !requireListeners {
		cmd.Env = append(cmd.Env, "LOCALLINK_SETUP_WINDOW_ONLY=1")
	}
	if plan != nil && plan.vdd {
		cmd.Env = append(cmd.Env, "LOCALLINK_SETUP_VDD=1")
	}
	if plan != nil && plan.boot {
		cmd.Env = append(cmd.Env, "LOCALLINK_SETUP_BOOT=1")
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	deadline := time.Now().Add(13 * time.Second)
	for time.Now().Before(deadline) {
		if progress, e := os.ReadFile(ready.Name()); e == nil &&
			(string(progress) == "ready" || (!requireListeners && string(progress) == "window")) {
			if updating {
				current, err := startupPath()
				if err != nil {
					return err
				}
				if !strings.EqualFold(current, previousStartup) {
					return errors.New("Автозапуск изменился во время обновления. Повтори попытку.")
				}
			}
			switch {
			case plan != nil && plan.startup, plan == nil && (!updating || previousStartup != ""):
				e = setStartup(target)
			case plan != nil && previousStartup != "":
				e = setStartup("")
			}
			if e != nil {
				return e
			}
			pid := uint32(cmd.Process.Pid)
			committed = true
			_ = cmd.Process.Release()
			if plan != nil && plan.ready != nil {
				plan.ready(pid)
			}
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("Новая версия не подтвердила запуск обоих портов. Восстанавливаю предыдущую.")
}

func signalSetupReady() { signalSetupState("ready") }

func signalSetupState(state string) {
	result := os.Getenv("LOCALLINK_SETUP_RESULT")
	if !strings.HasPrefix(filepath.Base(result), ".setup-ready-") {
		return
	}
	preferences, e := cProfilePath()
	if e != nil || !strings.EqualFold(filepath.Dir(result), filepath.Dir(preferences)) {
		return
	}
	path, e := localC(result)
	if e != nil {
		return
	}
	// Never recreate a result removed by an installer that has already rolled back.
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0600)
	if e != nil {
		return
	}
	_, _ = io.WriteString(f, state)
	_ = f.Close()
}

func showSetup(text string) {
	msg, _ := syscall.UTF16PtrFromString(text)
	title, _ := syscall.UTF16PtrFromString("LocalLink · настройка")
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x40)
}

func init() {
	localWindowsSetup = func(args []string) bool {
		if len(args) > 0 && args[0] == "--setup-privileged" {
			os.Exit(runSetupPrivileged(args))
		}
		if len(args) == 2 && args[0] == "--install-display" {
			runElevatedDisplayInstall(args[1])
			return true
		}
		if len(args) == 0 && updateFiles != nil {
			if err := manualUpdate(); err != nil {
				showSetup("Обновление не завершено. " + err.Error())
			}
			return true
		}
		if len(args) != 1 || !strings.HasPrefix(args[0], "--setup-c-for-mac=") {
			return false
		}
		e := setupTrustedHost(strings.TrimPrefix(args[0], "--setup-c-for-mac="))
		if e != nil {
			showSetup("Не включено: " + e.Error())
			return true
		}
		return true
	}
}
func stopTrusted() {
	cancelHostRetry()
	w.hostPaused = false
	stopFiles()
	stopDesktop()
	w.hostProfile = nil
}
func hostBind(profile *hostPreferences) string {
	// The saved address is a routing hint. Policy authorization is independent
	// of the route and checks possession of the saved certificate.
	route := profile.Peer
	if profile.Home && profile.VerifiedOwner(w.dev) {
		route = w.dev.CurrentIP(profile.Owner.Pin, profile.Owner.Host)
	} else if w.dev != nil && len(profile.Devices) > 0 {
		for _, grant := range profile.Devices {
			if v, e := w.dev.Grant(grant.Host, 0); e == nil && v.Pin == grant.Pin {
				route = w.dev.CurrentIP(grant.Pin, grant.Host)
				break
			}
		}
	}
	if route != "" {
		if ip := transfer.PreferredLocalIP(route); ip != "" {
			return ip
		}
	}
	saved := strings.TrimSpace(get(w.ip))
	ips := transfer.LocalIPs()
	for _, ip := range ips {
		if ip == saved {
			return ip
		}
	}
	if len(ips) > 0 {
		return ips[0]
	}
	return ""
}

func startTrusted(profile *hostPreferences) error {
	policy, err := profile.Policy()
	if err != nil {
		return err
	}
	w.hostProfile = profile
	softwareVideo.Store(profile.Encoder == "cpu")
	dxgiOutput.Store(profile.DXGIOutput)
	setDisplayPolicy(profile.Display)
	local := hostBind(profile)
	if local == "" {
		return errors.New("нет локального IPv4. Проверь подключение в разделе «Устройства».")
	}
	ip := strings.TrimSpace(local)
	set(w.ip, ip)
	set(w.folder, profile.Folder)
	var fileErr, desktopErr error
	if w.rx == nil {
		fileErr = startTrustedFiles(profile, policy, ip)
	}
	if w.desktopStop == nil {
		desktopErr = ensureDesktop()
	} else if !w.videoOn {
		w.video.EnableManaged()
		w.audio.EnableManaged()
	}
	if desktopErr == nil && !w.videoOn {
		w.videoOn = true
		w.audioOn = true
		// Network-driven listener restarts must respect a local input stop.
		if !w.inputPaused {
			w.control.EnableManaged()
			w.inputOn = true
			set(w.inputBtn, "Стоп ввода")
		} else {
			set(w.inputBtn, "Возобновить ввод")
		}
		set(w.audioBtn, "Остановить звук")
	}
	if fileErr != nil {
		fileErr = fmt.Errorf("приём файлов: %w", fileErr)
	}
	if desktopErr != nil {
		desktopErr = fmt.Errorf("рабочий стол: %w", desktopErr)
	}
	if fileErr == nil && desktopErr == nil {
		logLine("Порты открыты. Входящие файлы: " + profile.Folder)
	}
	return errors.Join(fileErr, desktopErr)
}
func startTrustedFiles(profile *hostPreferences, policy *transfer.AccessPolicy, ip string) error {
	if _, err := localC(profile.Folder); err != nil {
		return err
	}
	if err := os.MkdirAll(profile.Folder, 0700); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var files *transfer.PairReceiver
	files = w.dev.Receiver(func(q transfer.PairRequest) {
		ui(func() {
			if w.receiver != files || !w.pairingOpen {
				return
			}
			w.incoming = q
			set(w.incomingLabel, "Запрос от "+q.Endpoint+" · "+q.Comparison)
		})
	})
	files.UseAccessPolicy(policy)
	files.SetPairingOpen(w.pairingOpen)
	files.DescribeHost(displayFacts)
	files.ConfigureFiles(w.video.ViewingDevice, false, showFileProgress)
	files.LimitHostFiles()
	end, e := files.ListenFiles(ctx, net.JoinHostPort(ip, fmt.Sprint(transfer.Port)), profile.Folder, func(line string) { ui(func() { logLine(line) }) })
	if e != nil {
		cancel()
		return e
	}
	files.ServeDiscovery(ctx, func(line string) { ui(func() { logLine(line) }) })
	w.rx = cancel
	w.receiver = files
	filesListener.Store(files)
	w.updateHostUI()
	go func() {
		e := <-end
		ui(func() {
			if w.receiver == files {
				stopFiles()
				if e != nil {
					logLine("Приём файлов: " + e.Error())
					retryLostHost()
				}
			}
		})
	}()
	return nil
}

func saveHostAccess(p *hostPreferences) error {
	path, e := cProfilePath()
	if e != nil {
		return e
	}
	if _, e = p.Policy(); e != nil {
		return e
	}
	if !filepath.IsAbs(p.Folder) {
		return errors.New("Выбери папку приёма на C:.")
	}
	if _, e = localC(p.Folder); e != nil {
		return e
	}
	if p.DXGIOutput > math.MaxInt32 {
		return errors.New("Некорректный индекс выхода DXGI.")
	}
	if !p.Display.valid() {
		return errors.New("Неизвестный режим выбора дисплея.")
	}
	data, e := json.MarshalIndent(p, "", "  ")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".trusted-host-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, ew := f.Write(data)
	if e = errors.Join(ew, f.Sync(), f.Close()); e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
