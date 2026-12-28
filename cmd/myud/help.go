package main

import (
	"fmt"
	"io"
	"runtime"
)

func usage(w io.Writer) {
	p := newPrinter(w)
	p.title("MyUD Agent")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Служебная программа, которая связывает вашу машину с MyUD.")
	fmt.Fprintln(w, "  Агент сам подключается к серверу — открывать порты не нужно.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+p.bold("Команды"))
	p.item("login", "Привязать машину к аккаунту MyUD", 10)
	p.item("run", "Запустить агента (обычно им управляет служба)", 10)
	p.item("status", "Показать, привязана ли машина", 10)
	p.item("update", "Проверить и установить обновление", 10)
	p.item("uninstall", "Полностью удалить агент с машины", 10)
	p.item("version", "Показать версию", 10)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+p.bold("Справка по команде"))
	fmt.Fprintf(w, "    %s\n", p.command("myud login --help"))
	fmt.Fprintf(w, "    %s\n", p.command("myud run --help"))
	fmt.Fprintf(w, "    %s\n", p.command("myud status --help"))
	fmt.Fprintf(w, "    %s\n", p.command("myud update --help"))
	fmt.Fprintf(w, "    %s\n", p.command("myud uninstall --help"))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+p.bold("Для опытных пользователей (переменные окружения)"))
	p.item("MYUD_CONFIG", "файл с данными привязки", 13)
	p.item("MYUD_SERVER", "адрес сервера MyUD", 13)
}

func loginUsage(w io.Writer) {
	p := newPrinter(w)
	p.title("Привязка машины к MyUD")
	fmt.Fprintln(w)
	p.flags("myud login [параметры]", []flagHelp{
		{label: "--name ИМЯ", description: "название машины в разделе «Агенты»"},
		{label: "--server АДРЕС", description: "адрес сервера MyUD (по умолчанию https://myud.ru)"},
		{label: "--config ФАЙЛ", description: "файл с данными привязки"},
		{label: "--verbose", description: "показать технические подробности"},
		{label: "--help", description: "показать эту справку"},
	})
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Команда покажет ссылку и код подтверждения. Откройте ссылку,")
	fmt.Fprintln(w, "  войдите через Яндекс ID и подтвердите машину.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Если агент уже установлен, нужны права администратора:")
	fmt.Fprintf(w, "      %s\n", p.command("sudo myud login"))
}

func runUsage(w io.Writer) {
	p := newPrinter(w)
	p.title("Запуск агента MyUD")
	fmt.Fprintln(w)
	p.flags("myud run [параметры]", []flagHelp{
		{label: "--config ФАЙЛ", description: "файл с данными привязки"},
		{label: "--verbose", description: "показать технические подробности"},
		{label: "--help", description: "показать эту справку"},
	})
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Обычно агента запускает служба myud.service. Запускайте его вручную")
	fmt.Fprintln(w, "  только для проверки:")
	fmt.Fprintf(w, "      %s\n", p.command("sudo myud run"))
}

func statusUsage(w io.Writer) {
	p := newPrinter(w)
	p.title("Состояние агента MyUD")
	fmt.Fprintln(w)
	p.flags("myud status [параметры]", []flagHelp{
		{label: "--config ФАЙЛ", description: "файл с данными привязки"},
		{label: "--verbose", description: "показать технические подробности"},
		{label: "--help", description: "показать эту справку"},
	})
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Команда показывает, привязана ли машина к MyUD.")
	fmt.Fprintln(w, "  Если агент установлен, нужны права администратора:")
	fmt.Fprintf(w, "      %s\n", p.command("sudo myud status"))
}

func updateUsage(w io.Writer) {
	p := newPrinter(w)
	p.title("Обновление агента MyUD")
	fmt.Fprintln(w)
	p.flags("myud update [параметры]", []flagHelp{
		{label: "--check", description: "только проверить, есть ли новая версия"},
		{label: "--quiet", description: "не выводить сообщение, если обновлений нет"},
		{label: "--verbose", description: "показать технические подробности"},
		{label: "--help", description: "показать эту справку"},
	})
	fmt.Fprintln(w)
	if runtime.GOOS == "windows" {
		fmt.Fprintln(w, "  Автообновление работает, пока открыт трей. Для ручной установки")
		fmt.Fprintln(w, "  выберите «Проверить обновления» или выйдите из трея и выполните .\\myud.exe update.")
		return
	}
	fmt.Fprintln(w, "  Для установки обновления нужны права администратора:")
	fmt.Fprintf(w, "      %s\n", p.command("sudo myud update"))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  После установки агент проверяет обновления раз в сутки через")
	fmt.Fprintln(w, "  systemd-таймер и устанавливает новую версию автоматически.")
}

func uninstallUsage(w io.Writer) {
	p := newPrinter(w)
	p.title("Удаление агента MyUD")
	fmt.Fprintln(w)
	p.flags("myud uninstall [параметры]", []flagHelp{
		{label: "--verbose", description: "показать технические подробности"},
		{label: "--help", description: "показать эту справку"},
	})
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Команда удаляет программу, привязку и настройки MyUD Agent.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Сначала отвяжите агента в разделе «Агенты» на myud.ru. Если локальная")
	fmt.Fprintln(w, "  привязка ещё существует, команда проверит её на сервере и не позволит")
	fmt.Fprintln(w, "  удалить агент, пока он не отвязан.")
	fmt.Fprintln(w, "  Затем потребуется два подтверждения разными фразами в интерактивном")
	fmt.Fprintln(w, "  терминале; конвейер и перенаправленный ввод не подходят.")
	fmt.Fprintln(w)
	if runtime.GOOS == "windows" {
		fmt.Fprintln(w, "  Выйдите из трея и выполните в PowerShell: .\\myud.exe uninstall")
		return
	}
	fmt.Fprintln(w, "  Для удаления нужны права администратора:")
	fmt.Fprintf(w, "      %s\n", p.command("sudo myud uninstall"))
}
