# MyUD Agent

Исходный код агента MyUD для Linux.

## Сборка

Требуется Go 1.24 или новее.

```sh
go build ./cmd/myud
go test ./...
```

## Запуск

```text
myud login
myud run
myud status
myud version
```

`myud login` привязывает машину к аккаунту MyUD, `myud run` запускает агента.
