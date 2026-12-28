package main

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"runtime"
	"strings"
	"time"

	"fyne.io/systray"
	"github.com/MyUD-ru/agent/internal/agent"
	"github.com/MyUD-ru/agent/internal/buildinfo"
	"github.com/MyUD-ru/agent/internal/pairing"
	"github.com/MyUD-ru/agent/internal/state"
	"golang.org/x/sys/windows"
)

//go:embed myud.ico
var icon []byte

func main() {
	name, _ := os.Hostname()
	if strings.TrimSpace(name) == "" {
		name = "MyUD Windows"
	}
	mutex, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(`Local\MyUD.Agent.Tray`))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if err != nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	systray.Run(func() {
		systray.SetIcon(icon)
		menu := trayMenu{
			status: systray.AddMenuItem("MyUD Agent", ""),
			start:  systray.AddMenuItem("Запустить", "Подключить агент к MyUD"),
			stop:   systray.AddMenuItem("Остановить", "Остановить подключение к MyUD"),
			link:   systray.AddMenuItem("Привязать к MyUD…", "Подтвердить привязку в браузере"),
		}
		systray.AddSeparator()
		menu.quit = systray.AddMenuItem("Выйти", "Остановить агент и убрать значок")
		menu.status.Disable()
		go menu.run(ctx, name)
	}, cancel)
}

type trayMenu struct {
	status, start, stop, link, quit *systray.MenuItem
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

func (m trayMenu) run(ctx context.Context, name string) {
	path, pathErr := state.DefaultPath()
	var (
		cancel     context.CancelFunc
		result     <-chan error
		connection <-chan bool
		pairCode   <-chan string
		pairingJob bool
	)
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

	startAgent()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.start.ClickedCh:
			if result == nil {
				startAgent()
			}
		case <-m.link.ClickedCh:
			if result == nil && pathErr == nil {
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
				startAgent()
			case errors.Is(err, agent.ErrUnauthorized):
				m.show("Привяжите машину заново", false)
			case err != nil && !errors.Is(err, context.Canceled) && wasPairing:
				m.show("Не удалось привязать машину", false)
			case err != nil && !errors.Is(err, context.Canceled):
				m.show("Не удалось запустить агент", false)
			default:
				m.show("Остановлен", false)
			}
		case <-m.quit.ClickedCh:
			if result != nil {
				cancel()
				<-result
			}
			systray.Quit()
			return
		}
	}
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
