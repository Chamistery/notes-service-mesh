# ДЗ 3. Service mesh и отправка заметок по почте

Notes хранит заметки, а отдельный сервис Mailer отправляет выбранную заметку получателю из настроек. Команда запуска поднимает оба приложения, два sidecar-прокси nginx и тестовый почтовый сервер Mailpit. Письма по умолчанию попадают в локальный почтовый ящик.

## Что установить

Для запуска стенда нужен Docker с Docker Compose версии 2.20 или новее. При первой сборке Docker скачает образы и зависимости. Go, nginx, OpenSSL и Mailpit входят в состав образов.

- **macOS.** Установите и запустите Docker Desktop. Compose входит в комплект. [Установка Docker Desktop для Mac](https://docs.docker.com/desktop/setup/install/mac-install/)
- **Windows.** Установите Docker Desktop с WSL 2 и включите интеграцию с вашим дистрибутивом. Команды ниже выполняйте в терминале WSL. [Установка Docker Desktop для Windows](https://docs.docker.com/desktop/setup/install/windows-install/) · [Настройка WSL](https://docs.docker.com/desktop/features/wsl/)
- **Linux.** Установите и запустите Docker Engine. Вместе с ним установите плагины Buildx и Compose (в официальных пакетах для Ubuntu и Debian — `docker-buildx-plugin` и `docker-compose-plugin`). [Инструкции для дистрибутивов Linux](https://docs.docker.com/engine/install/)

Перед запуском проверьте, что команда `docker version` выводит разделы `Client` и `Server`, а `docker compose version` показывает версию Compose.

Для примера с отправкой письма понадобятся `curl` и Python 3 на хосте. Для сквозного теста достаточно Python 3 со стандартной библиотекой и запущенного стенда.

## Запуск

Выполните команду из корня репозитория.

```sh
docker compose up --build -d --wait
```

API доступен по адресу `https://localhost:8443`, почтовый ящик — по адресу `https://localhost:8025`. Оба порта опубликованы на loopback. Скопируйте корневой сертификат на хост и проверьте ответ API.

```sh
mkdir -p bin
docker compose cp mesh-init:/out/public/ca.crt bin/mesh-ca.crt
curl --cacert bin/mesh-ca.crt https://localhost:8443/notes
```

## Создать заметку и отправить письмо

Первая команда с `curl` создаёт заметку и сохраняет её ID. Вторая отправляет эту заметку, третья показывает письма в Mailpit.

```sh
API=https://localhost:8443
CA=bin/mesh-ca.crt
NOTE_ID=$(curl -fsS --cacert "$CA" "$API/notes" \
  -H 'Content-Type: application/json' \
  -d '{"title":"Покупки","content":"Купить чай"}' \
  | python3 -c 'import json, sys; print(json.load(sys.stdin)["id"])')
curl -i --cacert "$CA" -X POST "$API/notes/$NOTE_ID/send"
curl -fsS --cacert "$CA" https://localhost:8025/api/v1/messages
```

Mailer возвращает `204 No Content`, когда SMTP-сервер принял письмо. В Mailpit появится письмо на `student@example.test` с темой «Покупки» и текстом заметки. Для отсутствующей заметки ответ — `404`, для ошибки связи с Notes или SMTP — `502`. Повторный POST отправляет ещё одно письмо.

## Как защищён трафик

| Соединение | Защита |
| --- | --- |
| Клиент → nginx при Mailer | HTTPS. Этот прокси принимает запросы к API на порту 8443. |
| nginx при Mailer → nginx при Notes | mTLS на порту 9443. Прокси Mailer проверяет CA и имя `notes-proxy`. Прокси Notes требует клиентский сертификат. |
| Приложение ↔ собственный sidecar | HTTP через `127.0.0.1`. Каждая пара контейнеров делит сетевое пространство. Все слушающие порты приложения Notes привязаны к loopback его пары. |
| Mailer → Mailpit | SMTP поверх TLS с начала соединения. Mailer проверяет CA и имя `smtp`. |
| Клиент → веб-интерфейс и API Mailpit | HTTPS на порту 8025 с сертификатом от того же CA. |

Запросы к `/notes` проходят через оба прокси в Notes. Запрос `POST /notes/{id}/send` попадает в Mailer. Он читает заметку через локальный порт своего sidecar и отправляет её по SMTP. TLS для API обслуживает nginx, поэтому исходный код Notes остался прежним.

Одноразовый сервис `mesh-init` читает описание узлов и маршрутов, генерирует конфигурации nginx и выпускает сертификаты. Compose запускает прокси после успешного завершения генератора. Закрытый ключ CA хранится в отдельном Docker-томе, доступном только генератору. При обычном перезапуске сохраняется тот же CA. [Описание топологии](mesh/topology.json) · [Генератор](mesh/generate.py)

## Настройки почты и портов

Для смены получателя создайте файл `.env` рядом с `compose.yaml`, добавьте строку `MAIL_TO=reader@example.test` и снова выполните `docker compose up -d --wait`.

| Переменная | По умолчанию | Назначение |
| --- | --- | --- |
| `MAIL_TO` / `MAIL_FROM` | `student@example.test` / `notes@example.test` | Получатель и отправитель |
| `SMTP_ADDR` | `smtp:1025` | Адрес SMTP-сервера с implicit TLS. Для внешнего сервера обычно используется порт 465. |
| `SMTP_CA_FILE` | `/tls/ca.crt` | Путь к CA внутри Mailer. Для сервера с публичным сертификатом задайте `SMTP_CA_FILE=` и Mailer использует системные корневые сертификаты. |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | пусто | Пара учётных данных для серверов с SMTP AUTH PLAIN |
| `MESH_PORT` / `MAILPIT_PORT` | `8443` / `8025` | Порты на хосте для API и почтового ящика |

## Проверка и остановка

```sh
./scripts/test-mesh.py     # сквозной тест на запущенном стенде, требуется Python 3
docker compose down       # остановить стенд, сохранив тома с сертификатами
```

Сквозной тест проверяет HTTPS, обязательный клиентский сертификат на входе в Notes и доставку письма с кириллицей в Mailpit. После проверки он удаляет созданную заметку и письмо. Notes хранит данные в памяти, поэтому при остановке приложения заметки теряются. Для модульных и протокольных тестов на хосте установите Go 1.26.4 или новее и выполните `go test ./...`.
