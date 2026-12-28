package main

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"fyne.io/systray"
	"github.com/MyUD-ru/agent/internal/agent"
	"github.com/MyUD-ru/agent/internal/buildinfo"
	"github.com/MyUD-ru/agent/internal/pairing"
	"github.com/MyUD-ru/agent/internal/state"
	"github.com/MyUD-ru/agent/internal/update"
	"golang.org/x/sys/windows"
)

//go:embed myud.ico
var icon []byte

func main() {
	name, _ := os.Hostname()
	if strings.TrimSpace(name) == "" {
		name = "MyUD Windows"
	}
	unlock, err := update.LockDesktop()
	if err != nil {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		unlock()
		return
	}
	update.ClearWindowsBackups(filepath.Dir(executable))
	restart := make(chan bool, 1)
	start := len(os.Args) < 2 || os.Args[1] != "--stopped"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	systray.Run(func() {
		systray.SetIcon(icon)
		menu := trayMenu{
			status: systray.AddMenuItem("MyUD Agent", ""),
			start:  systray.AddMenuItem("Запустить", "Подключить агент к MyUD"),
			stop:   systray.AddMenuItem("Остановить", "Остановить подключение к MyUD"),
			link:   systray.AddMenuItem("Привязать к MyUD…", "Подтвердить привязку в браузере"),
			check:  systray.AddMenuItem("Проверить обновления", "Установить новую версию агента"),
		}
		systray.AddSeparator()
		menu.quit = systray.AddMenuItem("Выйти", "Остановить агент и убрать значок")
		menu.status.Disable()
		go menu.run(ctx, name, filepath.Dir(executable), start, restart)
	}, cancel)
	unlock()
	select {
	case running := <-restart:
		var args []string
		if !running {
			args = []string{"--stopped"}
		}
		command := exec.Command(executable, args...)
		if command.Start() == nil {
			_ = command.Process.Release()
		}
	default:
	}
}

type trayMenu struct {
	status, start, stop, link, check, quit *systray.MenuItem
}

func (m trayMenu) show(message string, busy bool) {
	m.status.SetTitle(message)
	systray.SetTooltip("MyUD Agent · " + message)
	if busy {
		m.start.Disable()
		m.link.Disable()
		m.stop.Enable()
	} else {
		m.start.Enable()
		m.link.Enable()
		m.stop.Disable()
	}
}

func (m trayMenu) run(ctx context.Context, name, directory string, running bool, restart chan<- bool) {
	path, pathErr := state.DefaultPath()
	updateCtx, cancelUpdate := context.WithCancel(ctx)
	defer cancelUpdate()
	firstCheck := time.NewTimer(10 * time.Second)
	defer firstCheck.Stop()
	dailyCheck := time.NewTicker(24 * time.Hour)
	defer dailyCheck.Stop()
	var (
		cancel     context.CancelFunc
		result     <-chan error
		connection <-chan bool
		pairCode   <-chan string
		pairingJob bool
		updateDone <-chan desktopUpdate
	)
	checkUpdate := func() {
		if updateDone != nil || pairingJob {
			return
		}
		m.check.SetTitle("Проверяем обновления…")
		m.check.Disable()
		done := make(chan desktopUpdate, 1)
		updateDone = done
		go func() {
			if buildinfo.Version == "dev" {
				done <- desktopUpdate{err: errors.New("локальная сборка")}
				return
			}
			checkCtx, stop := context.WithTimeout(updateCtx, 4*time.Minute)
			defer stop()
			result, err := update.New(buildinfo.Version).UpdateWindows(checkCtx, directory)
			done <- desktopUpdate{updated: result.Updated, err: err}
		}()
	}
	startAgent := func() {
		if pathErr != nil {
			m.show("Не удалось открыть папку настроек", false)
			return
		}
		st, err := state.Load(path)
		if err != nil {
			if errors.Is(err, state.ErrNotLinked) {
				m.show("Машина ещё не привязана", false)
			} else {
				m.show("Не удалось прочитать привязку", false)
			}
			return
		}
		jobCtx, stop := context.WithCancel(ctx)
		changes := make(chan bool)
		runner, err := agent.New(agent.Config{
			WSURL:   st.WSURL,
			Token:   st.Token,
			Version: buildinfo.Version,
			OnConnectionChange: func(connected bool) {
				select {
				case changes <- connected:
				case <-jobCtx.Done():
				}
			},
		})
		if err != nil {
			stop()
			m.show("Привяжите машину заново", false)
			return
		}
		m.show("Подключаемся…", true)
		cancel, connection = stop, changes
		result = runAsync(jobCtx, runner.Run)
	}

	if running {
		startAgent()
	} else {
		m.show("Остановлен", false)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.start.ClickedCh:
			if result == nil {
				running = true
				startAgent()
			}
		case <-m.link.ClickedCh:
			if result == nil && pathErr == nil && updateDone == nil {
				jobCtx, stop := context.WithCancel(ctx)
				codes := make(chan string, 1)
				cancel, pairingJob = stop, true
				pairCode = codes
				m.show("Открываем привязку…", true)
				result = runAsync(jobCtx, func(ctx context.Context) error {
					return link(ctx, path, name, codes)
				})
			}
		case code := <-pairCode:
			m.show("Подтвердите привязку. Код: "+code, true)
		case <-m.stop.ClickedCh:
			if result != nil {
				running = false
				cancel()
				m.show("Останавливаем…", true)
			}
		case connected := <-connection:
			if connected {
				m.show("На связи", true)
			} else {
				m.show("Подключаемся…", true)
			}
		case err := <-result:
			cancel()
			result, connection, pairCode = nil, nil, nil
			wasPairing := pairingJob
			pairingJob = false
			switch {
			case err == nil && wasPairing:
				running = true
				startAgent()
			case errors.Is(err, agent.ErrUnauthorized):
				running = false
				m.show("Привяжите машину заново", false)
			case err != nil && !errors.Is(err, context.Canceled) && wasPairing:
				m.show("Не удалось привязать машину", false)
			case err != nil && !errors.Is(err, context.Canceled):
				m.show("Не удалось запустить агент", false)
			default:
				m.show("Остановлен", false)
			}
		case <-firstCheck.C:
			checkUpdate()
		case <-dailyCheck.C:
			checkUpdate()
		case <-m.check.ClickedCh:
			checkUpdate()
		case resultUpdate := <-updateDone:
			updateDone = nil
			m.check.Enable()
			switch {
			case resultUpdate.updated:
				if result != nil {
					cancel()
					<-result
				}
				restart <- running
				systray.Quit()
				return
			case resultUpdate.err != nil:
				m.check.SetTitle("Повторить проверку обновлений")
			default:
				m.check.SetTitle("Обновлений нет · проверить снова")
			}
		case <-m.quit.ClickedCh:
			cancelUpdate()
			if updateDone != nil {
				<-updateDone
			}
			if result != nil {
				cancel()
				<-result
			}
			systray.Quit()
			return
		}
	}
}

type desktopUpdate struct {
	updated bool
	err     error
}

func runAsync(ctx context.Context, action func(context.Context) error) <-chan error {
	done := make(chan error, 1)
	go func() {
		err := action(ctx)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		done <- err
	}()
	return done
}

func link(ctx context.Context, path, name string, codes chan<- string) error {
	client, err := pairing.New("https://myud.ru", nil, "myud/"+buildinfo.Version)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var browserErr error
	identity, err := client.Link(ctx, pairing.Options{
		Name: name, Platform: runtime.GOOS, Arch: runtime.GOARCH, Version: buildinfo.Version,
		OnPrompt: func(prompt pairing.Prompt) {
			codes <- prompt.UserCode
			target := prompt.VerificationURIComplete
			if target == "" {
				target = prompt.VerificationURI
			}
			targetPtr, err := windows.UTF16PtrFromString(target)
			if err == nil {
				err = windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), targetPtr, nil, nil, windows.SW_SHOWNORMAL)
			}
			if err != nil {
				browserErr = err
				cancel()
			}
		},
	})
	if browserErr != nil {
		return browserErr
	}
	if err != nil {
		return err
	}
	return state.Save(path, &state.State{
		Server: client.BaseURL(), AgentID: identity.AgentID, Token: identity.Token,
		WSURL: identity.WSURL, Name: name, PairedAt: time.Now().UTC(),
	})
}
