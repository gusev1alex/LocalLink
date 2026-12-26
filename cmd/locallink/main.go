package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"locallink/internal/presence"
	"locallink/internal/transfer"
	"locallink/internal/update"
)

var launchGUI func()
var localWindowsSetup func([]string) bool

func main() {
	if localWindowsSetup != nil && localWindowsSetup(os.Args[1:]) {
		return
	}
	if len(os.Args) == 1 && launchGUI != nil {
		launchGUI()
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if os.Getenv("LOCALLINK_AU_TAIL") == "1" {
		ctx = transfer.WithAUTail(ctx)
	}
	ctx = transfer.WithExpectedPeer(ctx, os.Getenv("LOCALLINK_EXPECTED_PIN"))
	if err := run(ctx, os.Args[1:], transfer.DeviceForUser, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "Ошибка:", err)
		if errors.Is(err, transfer.ErrMediaInterrupted) {
			os.Exit(75) // Native clients retry temporary media failures.
		}
		if errors.Is(err, transfer.ErrMediaBusy) {
			os.Exit(76)
		}
		if errors.Is(err, transfer.ErrMediaDenied) {
			os.Exit(77)
		}
		if errors.Is(err, transfer.ErrVideoProfile) {
			os.Exit(78)
		}
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string, openDevice func() (*transfer.Device, error), output io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("commands: ips, receive, send, check")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	log := func(s string) { fmt.Fprintln(output, s) }
	switch args[0] {
	case "updates":
		if len(args) != 3 || (args[1] != update.Stable && args[1] != update.Preview) || (args[2] != "once" && args[2] != "watch") {
			return errors.New("updates stable|preview once|watch")
		}
		client, err := update.New(transfer.Version)
		if err != nil {
			return err
		}
		watch := args[2] == "watch"
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		if watch {
			go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
		}
		enc := json.NewEncoder(output)
		client.Run(ctx, args[1], !watch, func(s update.Progress) {
			if enc.Encode(s) != nil {
				cancel()
			}
		})
		return nil
	case "search-pairing":
		found, err := presence.Search(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(found)
	case "ips":
		var preferred string
		if len(args) == 2 {
			preferred = transfer.PreferredLocalIP(args[1])
		}
		if preferred != "" {
			fmt.Println(preferred)
		}
		for _, ip := range transfer.LocalIPs() {
			if ip != preferred {
				fmt.Println(ip)
			}
		}
		return nil
	case "devices", "device-alias", "device-rates", "device-receive", "device-send", "device-quota", "file-history", "locate", "boot-status", "microphone":
		dev, e := openDevice()
		if e != nil {
			return e
		}
		switch args[0] {
		case "locate", "boot-status":
			if len(args) == 3 || len(args) == 4 {
				manual := ""
				if len(args) == 4 {
					manual = args[3]
				}
				timeout, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				ip, err := dev.Locate(timeout, args[1], args[2], manual, args[0] == "boot-status")
				if err == nil {
					log(ip)
				}
				return err
			}
		case "microphone":
			if len(args) == 2 {
				return dev.SendMicrophone(ctx, args[1], os.Stdin)
			}
		case "device-send":
			if len(args) == 4 {
				if v, err := strconv.ParseBool(args[3]); err == nil {
					return dev.SetSendFiles(args[1], args[2], v)
				}
			}
		case "device-quota":
			if len(args) == 4 {
				if v, err := strconv.ParseInt(args[3], 10, 64); err == nil {
					return dev.SetFileQuota(args[1], args[2], v)
				}
			}
		case "file-history":
			if len(args) == 2 {
				records, err := dev.FileHistory(args[1])
				if err != nil {
					return err
				}
				return json.NewEncoder(output).Encode(records)
			}
		case "devices":
			if len(args) == 1 {
				return json.NewEncoder(output).Encode(dev.Devices())
			}
		case "device-alias":
			if len(args) == 4 {
				return dev.SetDeviceAlias(args[1], args[2], args[3])
			}
		case "device-rates":
			if len(args) == 5 {
				send, e1 := strconv.ParseInt(args[3], 10, 64)
				receive, e2 := strconv.ParseInt(args[4], 10, 64)
				if e1 == nil && e2 == nil {
					return dev.SetFileSettings(args[1], args[2], transfer.FileSettings{SendKiB: send, ReceiveKiB: receive})
				}
			}
		case "device-receive":
			if len(args) == 4 {
				allow, err := strconv.ParseBool(args[3])
				if err == nil {
					return dev.SetReceiveFiles(args[1], args[2], allow)
				}
			}
		}
		return errors.New("некорректные настройки устройства")
	case "peers":
		dev, e := openDevice()
		if e != nil {
			return e
		}
		for _, ip := range dev.SavedHosts() {
			fmt.Println(ip)
		}
		return nil
	case "receive":
		ip := fs.String("ip", "", "local IPv4 address")
		folder := fs.String("folder", "", "save destination")
		events := fs.Bool("events", false, "emit structured file progress")
		trusted := fs.Bool("trusted", false, "only explicitly trusted devices")
		desktop := fs.String("desktop", "", "current local desktop peer")
		if e := fs.Parse(args[1:]); e != nil {
			return e
		}
		if *ip == "" || *folder == "" {
			return fmt.Errorf("both --ip and --folder are required")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		ctx, closeReceiver := context.WithCancel(ctx)
		defer closeReceiver()
		r := dev.Receiver(func(q transfer.PairRequest) {
			fmt.Printf("REQUEST %s %s %s\n", q.ID, q.Endpoint, q.Comparison)
		})
		var activity transfer.DesktopActivity
		activity.Set(dev, *desktop)
		r.ConfigureFiles(activity.ActiveFor, true, progressEvents(output, *events))
		r.SetPairingOpen(!*trusted)
		done, e := r.ListenFiles(ctx, net.JoinHostPort(*ip, strconv.Itoa(transfer.Port)), *folder, log)
		if e != nil {
			return e
		}
		r.ServeDiscovery(ctx, log)
		fmt.Println("READY")
		go func() {
			if *events {
				defer closeReceiver()
			}
			scan := bufio.NewScanner(os.Stdin)
			for scan.Scan() {
				parts := strings.Fields(scan.Text())
				if len(parts) == 0 {
					continue
				}
				if parts[0] == "device-receive" || parts[0] == "forget" {
					err := errors.New("некорректные настройки устройства")
					if parts[0] == "forget" && len(parts) == 3 {
						err = r.ForgetDevice(parts[1], parts[2])
					}
					if parts[0] == "device-receive" && len(parts) == 4 {
						if allow, e := strconv.ParseBool(parts[3]); e == nil {
							err = r.SetReceiveFiles(parts[1], parts[2], allow)
						}
					}
					if err != nil {
						fmt.Println("DEVICE ERROR", err)
					} else {
						fmt.Println("DEVICE OK")
					}
					continue
				}
				if len(parts) != 2 {
					continue
				}
				switch parts[0] {
				case "desktop":
					activity.Set(dev, parts[1])
				case "approve":
					if e := r.Approve(parts[1]); e != nil {
						fmt.Println("Ошибка:", e)
					} else {
						fmt.Println("PAIRED")
					}
				case "reject":
					r.Reject(parts[1])
					fmt.Println("Запрос отклонён.")
				}
			}
		}()
		return <-done
	case "pair":
		if len(args) != 2 {
			return fmt.Errorf("нужен IPv4 второго устройства")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		limited, cancel := context.WithTimeout(ctx, 85*time.Second)
		defer cancel()
		pair, e := dev.Pair(limited, args[1])
		if e != nil {
			return e
		}
		if !pair.Already() {
			fmt.Println("COMPARE " + pair.Comparison)
			var reply string
			if _, e = fmt.Fscan(os.Stdin, &reply); e != nil || reply != "confirm" {
				return fmt.Errorf("пара не подтверждена")
			}
			if e = pair.Confirm(limited); e != nil {
				return e
			}
		}
		fmt.Println("Подключено. Пара сохранена.")
		return nil
	case "control-test", "input":
		ack := args[0] == "input" && len(args) == 3 && args[2] == "--ack"
		if len(args) != 2 && !ack {
			return fmt.Errorf("нужен IPv4 Windows")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		c, e := dev.OpenDesktopControl(args[1])
		if e != nil {
			return e
		}
		defer c.Close()
		trace := dev.ClientTrace("mac-input")
		defer trace.Close()
		ctx = transfer.WithTrace(ctx, trace)
		if args[0] == "control-test" {
			if e := c.Send(ctx, transfer.Input{Kind: "probe"}); e != nil {
				return e
			}
			fmt.Println("Windows подтвердил безопасную кнопку LocalLink. Мышь и клавиатура не тронуты.")
			return nil
		}
		// Release even if the final event failed or the parent closed the pipe.
		defer func() {
			release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 400*time.Millisecond)
			defer cancel()
			_ = c.Send(release, transfer.Input{Kind: "release"})
		}()
		return forwardInput(ctx, os.Stdin, output, ack, c.Send)
	case "primary-display":
		if len(args) != 3 {
			return errors.New("Укажи сопряжённый ПК и идентификатор дисплея.")
		}
		dev, err := openDevice()
		if err != nil {
			return err
		}
		limited, stop := context.WithTimeout(ctx, 48*time.Second)
		defer stop()
		if err = dev.SetPrimaryDisplay(limited, args[1], args[2]); err != nil {
			return err
		}
		log("Основной дисплей подтверждён в Windows.")
		return nil
	case "host-status":
		if len(args) != 2 {
			return fmt.Errorf("нужен IPv4 Windows")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		limited, stop := context.WithTimeout(ctx, 4*time.Second)
		defer stop()
		return dev.HostStatus(limited, args[1], output)
	case "probe-video-profile":
		if len(args) != 4 {
			return errors.New("нужны IP Windows, идентификатор пары и видеопрофиль")
		}
		profile, e := transfer.DecodeVideoProfile(args[3])
		if e != nil {
			return e
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		limited, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		return dev.ProbeDesktopProfile(limited, args[1], args[2], profile, output)
	case "listen-audio":
		if len(args) != 2 {
			return fmt.Errorf("нужен IP-адрес Windows")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		return dev.ListenAudio(ctx, args[1], output)
	case "watch":
		if len(args) < 2 || len(args) > 3 {
			return fmt.Errorf("нужен IPv4, режим: 1080p60 или 1440p165-main10")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		mode := transfer.Video1080
		var report transfer.Message
		if os.Getenv("LOCALLINK_VIDEO_REPORT") == "1" {
			report = func(line string) { fmt.Fprintln(os.Stderr, line) }
		}
		if len(args) == 3 {
			if strings.HasPrefix(args[2], "{") {
				profile, err := transfer.DecodeVideoProfile(args[2])
				if err != nil {
					return err
				}
				return dev.WatchDesktopProfile(ctx, args[1], profile, output, report)
			}
			mode = transfer.VideoMode(args[2])
		}
		return dev.WatchDesktop(ctx, args[1], mode, output, report)
	case "forget":
		if len(args) < 2 || len(args) > 3 {
			return fmt.Errorf("нужен IPv4 второго устройства")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		if len(args) == 3 {
			e = dev.ForgetDevice(args[1], args[2])
		} else {
			e = dev.Forget(args[1])
		}
		if e != nil {
			return e
		}
		fmt.Println("Пара удалена.")
		return nil
	case "send":
		events := fs.Bool("events", false, "emit structured file progress")
		desktop := fs.String("desktop", "", "current local desktop peer")
		if e := fs.Parse(args[1:]); e != nil {
			return e
		}
		if fs.NArg() < 2 {
			return fmt.Errorf("выбери адрес и один или несколько файлов")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		var activity transfer.DesktopActivity
		activity.Set(dev, *desktop)
		if *events {
			go func() {
				scan := bufio.NewScanner(os.Stdin)
				for scan.Scan() {
					parts := strings.Fields(scan.Text())
					if len(parts) == 2 && parts[0] == "desktop" {
						activity.Set(dev, parts[1])
					}
				}
			}()
		}
		return dev.SendFiles(ctx, fs.Arg(0), fs.Args()[1:], log, activity.ActiveFor, progressEvents(output, *events))
	case "check":
		if len(args) != 2 {
			return fmt.Errorf("нужен IPv4 второго устройства")
		}
		dev, e := openDevice()
		if e != nil {
			return e
		}
		limited, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		msg, e := dev.Check(limited, args[1])
		if e == nil {
			log(msg)
		}
		return e
	default:
		return fmt.Errorf("unrecognized command: %s", args[0])
	}
}

func progressEvents(output io.Writer, enabled bool) transfer.FileEvents {
	if !enabled {
		return nil
	}
	return func(progress transfer.FileProgress) {
		data, _ := json.Marshal(progress)
		fmt.Fprintf(output, "FILE %s\n", data)
	}
}

func forwardInput(ctx context.Context, commands io.Reader, reply io.Writer, ack bool, send func(context.Context, transfer.Input) error) error {
	scan := bufio.NewScanner(commands)
	scan.Buffer(make([]byte, 0, 512), 512)
	for scan.Scan() {
		var input transfer.Input
		if json.Unmarshal(scan.Bytes(), &input) != nil {
			return errors.New("неверное событие")
		}
		step, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
		err := send(step, input)
		response := "\n"
		if errors.Is(err, transfer.ErrInputDisabled) {
			response = "!"
			err = nil
		}
		cancel()
		if err != nil {
			if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("%w: %w", transfer.ErrMediaInterrupted, err)
			}
			return err
		}
		if ack {
			if _, err := io.WriteString(reply, response); err != nil {
				return err
			}
		}
	}
	return scan.Err()
}
