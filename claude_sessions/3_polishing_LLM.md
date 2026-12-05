
ЗАДАНИЕ.md
на каком порту текущий сервис ?
Bash
IN
grep -rniE "port|:80[0-9]{2}|addr" --include=*.go --include=*.md --include=.env* . | grep -viE "import|report|support|export|transport" | head -30

OUT
(eval):1: no matches found: --include=*.go
Bash
IN
grep -rniE "listen|_port|addr" . --include='*.go' --include='*.md' --include='.env*' | head -30

OUT
./cmd/wbstocks/main.go:7://	wbstocks                 run the continuous service (HTTP UI on $HTTP_ADDR)
./cmd/wbstocks/main.go:9://	wbstocks -selfcheck       check connectivity to all three API addresses and exit
./cmd/wbstocks/main.go:38:	selfCheck := flag.Bool("selfcheck", false, "check connectivity to content/marketplace/common API addresses and exit")
./cmd/wbstocks/main.go:120:	server := &http.Server{Addr: cfg.HTTPAddr, Handler: ui}
./cmd/wbstocks/main.go:122:		logWriter.Infof("UI listening on %s", cfg.HTTPAddr)
./cmd/wbstocks/main.go:123:		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
./internal/envfile/envfile_test.go:10:	m, err := Parse([]byte("WB_TOKEN=abc123\nHTTP_ADDR=:8080\n"))
./internal/envfile/envfile_test.go:14:	if m["WB_TOKEN"] != "abc123" || m["HTTP_ADDR"] != ":8080" {
./internal/config/config.go:4:// Every address and secret the assignment requires to be "a setting, not a
./internal/config/config.go:45:	HTTPAddr string
./internal/config/config.go:88:		HTTPAddr:               ":8080",
./internal/config/config.go:161:	cfg.HTTPAddr = stringOr("HTTP_ADDR", cfg.HTTPAddr)
./internal/config/config_test.go:35:	// Default test-circuit addresses from the assignment, not production.
./internal/config/config_test.go:101:	env["HTTP_ADDR"] = ":9999"
./internal/config/config_test.go:119:	if cfg.HTTPAddr != ":9999" {
./internal/config/config_test.go:120:		t.Errorf("HTTPAddr = %q, want :9999", cfg.HTTPAddr)
./internal/syncengine/engine_test.go:74:		HTTPAddr:               ":0",
./internal/syncengine/engine.go:223:// addresses with the configured token.
./internal/syncengine/selfcheck_test.go:49:func TestSelfCheck_ReportsEachAddressIndependently(t *testing.T) {
./internal/syncengine/selfcheck_test.go:52:	// Break only the common-api address.
./README.md:18:Страница статуса и логов — `http://<HTTP_ADDR>/status` (по умолчанию
./.env.example:28:HTTP_ADDR=:8080
Сервис слушает порт 8080.

Это значение по умолчанию: HTTPAddr: ":8080" в internal/config/config.go:88.
Его можно переопределить переменной окружения HTTP_ADDR. В .env.example указано HTTP_ADDR=:8080.
Страница статуса открывается по адресу http://localhost:8080/status.
Реальный .env я не проверял. Если в нём задан другой HTTP_ADDR, будет использоваться он.

DECISIONS.md
окей, как запустить сервер
Bash Read README.md and list files
IN
sed -n 1,60p README.md; ls -a

OUT
# wbstocks

Сервис синхронизации остатков FBS-склада с Wildberries: раз в минуту
читает `stocks.csv`, сравнивает с фактическими остатками на WB и
отправляет расхождения — по умолчанию отдельным запросом на каждый товар,
с приоритетом и адаптивной скоростью под лимиты WB API. Go, без сторонних
зависимостей, без БД (состояние — в локальных файлах), без CI/CD.

## Запуск

```bash
cp .env.example .env   # заполнить WB_TOKEN (и WB_WAREHOUSE_ID, если складов
                        # у продавца больше одного)
go build -o wbstocks ./cmd/wbstocks
./wbstocks
```

Страница статуса и логов — `http://<HTTP_ADDR>/status` (по умолчанию
`:8080`). Никакого подтверждения при первом запуске сервис не ждёт — после
старта он сразу читает CSV, резолвит каталог и начинает синхронизацию.

Дополнительные режимы:

```bash
./wbstocks -selfcheck   # проверить доступность всех трёх адресов WB и
                        # найти склад — то же самое, что кнопка «Проверка»
./wbstocks -once        # один полный проход (CSV -> WB) и выход
```

Все настройки — переменные окружения, см. `.env.example`; то же самое
можно положить в `.env` рядом с бинарником (реальная переменная окружения
всегда имеет приоритет над файлом).

## Что сделано

- Чтение `stocks.csv` раз в минуту (`SYNC_INTERVAL_SECONDS`); отсутствие
  или пустой файл — остатки обнуляются по всем товарам (как требует
  задание), без БД, только в памяти + файл состояния.
- Резолвинг баркод → `chrtId` через каталог карточек (нужен из-за перехода
  WB API на `chrtId`, см. `DECISIONS.md` §1) с периодическим обновлением.
- Приоритетная очередь: расхождения — в приоритете, совпавшие — нет;
  затронутые FIFO по времени расхождения; без гонок при параллельной
  отправке (покрыто тестами, включая стресс-тест под `-race`).
- Отправка по одному товару за запрос (по умолчанию) или пакетами до 1000
  с последующей сверкой каждого товара (резервный режим, переключается на
  странице статуса) — см. `DECISIONS.md` §2.
- Повтор при 409/429/5xx до успеха; durable-ошибки (400/413/422) — в
  «требует внимания» с причиной, не забивают очередь бесконечным повтором
  (см. `DECISIONS.md` §3); 401/403/404 — остановка синка с понятной
  причиной на экране.
- Адаптивная скорость (AIMD): меньше параллельных запросов при 429/409,
  плавный разгон при успехах.
- Подробный лог каждого запроса и ответа (токен маскируется), с ротацией
  по размеру.
- Страница статуса: когда был последний проход, сводка по приоритетам,
  текущий режим (с переключателем), кнопка «Проверка», список «требует
  внимания», поиск по баркоду, отдельная вкладка с логами.
- Тесты: юнит- и интеграционные для каждого пакета, включая конкретные
  кейсы из дев-плана (холодный старт без повторной отправки совпадающих,
  хронические повторяемые ошибки не морят голодом остальные товары,
.
..
.DS_Store
.env
.env.example
.gitignore
ЗАДАНИЕ.md
Claude outputs
CLAUDE.md
cmd
DECISIONS.md
go.mod
internal
plan-razrabotki.md
README.md
research-wb-stocks.md
stocks.csv
.env у вас уже есть, так что можно запускать. Из корня проекта:


go build -o wbstocks ./cmd/wbstocks
./wbstocks
Либо без сборки: go run ./cmd/wbstocks.

Перед запуском проверьте, что в .env заполнен WB_TOKEN. Если у продавца больше одного склада, нужен ещё WB_WAREHOUSE_ID.

Когда сервис запустится, страница статуса будет на http://localhost:8080/status.

Два дополнительных режима:

./wbstocks -selfcheck проверяет доступность трёх адресов WB и находит склад.
./wbstocks -once делает один полный проход (CSV → WB) и завершается.
Запустить сервис за вас?

.env
localhost не отвечает по go run ./cmd/wbstocks
Bash
IN
grep -E '^HTTP_ADDR' .env; (timeout 8 go run ./cmd/wbstocks 2>&1 | head -30) ; lsof -nP -iTCP:8080 -sTCP:LISTEN

OUT
Exit code 1
HTTP_ADDR=:8080
(eval):1: command not found: timeout
Bash
IN
go build -o /private/tmp/claude-501/s/392004066439/scratchpad/wbstocks ./cmd/wbstocks && (/private/tmp/claude-501/s/392004066439/scratchpad/wbstocks > /private/tmp/claude-501/s/392004066439/scratchpad/out.log 2>&1 & echo $! > /private/tmp/claude-501/s/392004066439/scratchpad/pid); sleep 4; cat /private/tmp/claude-501/s/392004066439/scratchpad/out.log | head -30; curl -s -o /dev/null -w "%{http_code}\n" localhost:8080/status; kill $(cat /private/tmp/claude-501/s/392004066439/scratchpad/pid)

OUT
Exit code 1
000
(eval):kill:1: kill 24501 failed: no such process
Bash
IN
/private/tmp/claude-501/s/392004066439/scratchpad/wbstocks 2>&1 | head -20; echo "exit=${pipestatus[1]}"; ls *.log logs 2>/dev/null

OUT
Exit code 1
exit=0
(eval):1: no matches found: *.log
Bash
IN
/private/tmp/claude-501/s/392004066439/scratchpad/wbstocks > /private/tmp/claude-501/s/392004066439/scratchpad/o2.log 2>&1; echo "exit=$?"; cat /private/tmp/claude-501/s/392004066439/scratchpad/o2.log | head; sed -n 25,135p cmd/wbstocks/main.go

OUT
exit=0
	"wbstocks/internal/applog"
	"wbstocks/internal/catalog"
	"wbstocks/internal/config"
	"wbstocks/internal/envfile"
	"wbstocks/internal/queue"
	"wbstocks/internal/ratecontrol"
	"wbstocks/internal/syncengine"
	"wbstocks/internal/wbclient"
	"wbstocks/internal/webui"
)

func main() {
	once := flag.Bool("once", false, "do one full sync pass and exit, instead of running continuously")
	selfCheck := flag.Bool("selfcheck", false, "check connectivity to content/marketplace/common API addresses and exit")
	envPath := flag.String("env", ".env", "path to a .env file (optional; real environment variables always take precedence)")
	flag.Parse()

	if err := run(*once, *selfCheck, *envPath); err != nil {
		fmt.Fprintln(os.Stderr, "wbstocks:", err)
		os.Exit(1)
	}
}

func run(once, selfCheck bool, envPath string) error {
	fileEnv, err := envfile.Load(envPath)
	if err != nil {
		return fmt.Errorf("load %s: %w", envPath, err)
	}
	cfg, err := config.Load(envfile.Lookup(fileEnv))
	if err != nil {
		return err
	}

	logWriter, err := applog.New(applog.Config{
		Path:         cfg.LogFilePath,
		MaxSizeBytes: int64(cfg.LogMaxSizeMB) << 20,
		Retention:    cfg.LogRetentionFiles,
		Token:        cfg.WBToken,
	})
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer logWriter.Close()

	client := wbclient.New(wbclient.Config{
		Token:              cfg.WBToken,
		ContentAPIBase:     cfg.ContentAPIBase,
		MarketplaceAPIBase: cfg.MarketplaceAPIBase,
		CommonAPIBase:      cfg.CommonAPIBase,
		HTTPClient:         &http.Client{Timeout: cfg.HTTPRequestTimeout},
		RequestTimeout:     cfg.HTTPRequestTimeout,
		Logger:             logWriter,
	})

	q := queue.New()
	cat := catalog.New()
	rate := ratecontrol.New(ratecontrol.Config{
		Start: cfg.StartInFlight,
		Min:   cfg.MinInFlight,
		Max:   cfg.MaxInFlightCeiling,
	})
	engine := syncengine.New(cfg, q, cat, client, rate, logWriter, cfg.StateFilePath)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if selfCheck {
		results := engine.SelfCheck(ctx)
		ok := true
		for _, r := range results {
			status := "OK"
			if !r.OK {
				status = "FAIL"
				ok = false
			}
			fmt.Printf("%-18s %-4s %s\n", r.Name, status, r.Detail)
		}
		if !ok {
			return fmt.Errorf("self-check failed")
		}
		return nil
	}

	if once {
		logWriter.Infof("starting one-pass run (-once)")
		if err := engine.RunOnce(ctx); err != nil {
			return err
		}
		st := engine.Status()
		fmt.Printf("done: total=%d priority1=%d priority2=%d attention=%d\n",
			st.Counts.Total, st.Counts.Priority1, st.Counts.Priority2, st.Counts.Attention)
		return nil
	}

	ui := webui.New(engine, cfg.LogFilePath)
	server := &http.Server{Addr: cfg.HTTPAddr, Handler: ui}
	go func() {
		logWriter.Infof("UI listening on %s", cfg.HTTPAddr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logWriter.Errorf("HTTP server: %v", err)
		}
	}()

	runErr := make(chan error, 1)
	go func() { runErr <- engine.Run(ctx) }()

	select {
	case <-ctx.Done():
	case err := <-runErr:
		if err != nil {
			logWriter.Errorf("engine stopped: %v", err)
Bash
IN
sed -n 135,170p cmd/wbstocks/main.go; grep -n "LOG_FILE" .env .env.example internal/config/config.go; ls -la; tail -15 wbstocks.log 2>/dev/null

OUT
Exit code 1
			logWriter.Errorf("engine stopped: %v", err)
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	server.Shutdown(shutdownCtx)
	return nil
}
.env:10:LOG_FILE_PATH=./data/wbstocks.log
.env.example:21:LOG_FILE_PATH=./data/wbstocks.log
internal/config/config.go:163:	cfg.LogFilePath = stringOr("LOG_FILE_PATH", cfg.LogFilePath)
total 312
drwxr-xr-x@ 18 tim  staff    576 Dec  5 09:38 .
drwxr-xr-x@ 22 tim  staff    704 Dec  3 13:48 ..
-rw-r--r--@  1 tim  staff   6148 Dec  5 09:33 .DS_Store
-rw-r--r--@  1 tim  staff    892 Dec  5 09:38 .env
-rw-------@  1 tim  staff   2654 Dec  5 00:36 .env.example
-rw-------@  1 tim  staff    160 Dec  5 00:36 .gitignore
-rw-r--r--@  1 tim  staff   4255 Dec  2 17:36 ЗАДАНИЕ.md
drwx------@  4 tim  staff    128 Dec  5 00:37 Claude outputs
-rw-------@  1 tim  staff   1460 Dec  5 00:36 CLAUDE.md
drwx------@  4 tim  staff    128 Dec  5 09:33 cmd
drwxr-xr-x   3 tim  staff     96 Dec  5 09:38 data
-rw-------@  1 tim  staff  10221 Dec  5 00:36 DECISIONS.md
-rw-------@  1 tim  staff     27 Dec  5 00:36 go.mod
drwx------@ 13 tim  staff    416 Dec  5 00:36 internal
-rw-------@  1 tim  staff  31845 Dec  4 22:30 plan-razrabotki.md
-rw-------@  1 tim  staff   6655 Dec  5 00:36 README.md
-rw-------@  1 tim  staff  11111 Dec  3 15:51 research-wb-stocks.md
-rw-r--r--@  1 tim  staff  56146 Dec  2 17:36 stocks.csv
Процесс сразу завершается с кодом 0 и ничего не пишет в консоль. Читаю его лог в data/.

Bash List data and read data/wbstocks.log
IN
ls -la data; tail -20 data/wbstocks.log

OUT
total 16
drwxr-xr-x   3 tim  staff    96 Dec  5 09:38 .
drwxr-xr-x@ 18 tim  staff   576 Dec  5 09:38 ..
-rw-r--r--   1 tim  staff  4919 Dec  5 09:40 wbstocks.log
2026-12-05T09:40:24.292074+03:00 [ERROR] engine stopped: syncengine: WB_WAREHOUSE_ID is not set and 2 warehouses were found (need exactly 1 to auto-detect); set WB_WAREHOUSE_ID explicitly
2026-12-05T09:40:28.270237+03:00 [INFO] UI listening on :8080
=== 2026-12-05T09:40:28.270268+03:00 GET https://marketplace-api.essentq.ru/api/v3/warehouses
--- request headers:
Authorization: Bearer ***MASKED***
--- request body:

--- response: 200 (317.330833ms)
--- response headers:
Content-Type: application/json
Date: Sat, 05 Dec 2026 06:40:27 GMT
Server: uvicorn
Via: 1.1 Caddy
X-Ratelimit-Remaining: 0
X-Request-Id: a658216259be44158579efc01586feea
Content-Length: 269
Alt-Svc: h3=":443"; ma=2592000
--- response body:
[{"name":"Склад Химки","officeId":491,"id":891995,"cargoType":1,"deliveryType":1,"isDeleting":false,"isProcessing":false},{"name":"Основной склад","officeId":229,"id":743542,"cargoType":1,"deliveryType":1,"isDeleting":false,"isProcessing":false}]
2026-12-05T09:40:28.587787+03:00 [ERROR] engine stopped: syncengine: WB_WAREHOUSE_ID is not set and 2 warehouses were found (need exactly 1 to auto-detect); set WB_WAREHOUSE_ID explicitly
Причина нашлась. Сервер стартует, но сразу останавливается: у продавца два склада, а WB_WAREHOUSE_ID в .env не задан. Из-за этого localhost:8080 не отвечает.

Нужно добавить в .env один из ID складов:

891995 — Склад Химки
743542 — Основной склад
Например, так:


WB_WAREHOUSE_ID=743542
После этого перезапустите go run ./cmd/wbstocks. Какой склад нужен, решаете вы, поэтому .env я сам не менял. Скажите, какой выбрать, и я пропишу его.

Побочное замечание: при ошибке движка процесс завершается с кодом 0 и ничего не печатает в консоль. Причина видна только в data/wbstocks.log. Могу сделать так, чтобы ошибка выводилась в stderr, а код выхода был ненулевым.

при запуска сервера сразу начнется синк остатков из файла ?
Да. Подтверждения сервис не ждёт. В README это сказано так: после старта он сразу читает CSV, резолвит каталог и начинает синхронизацию.

Порядок такой:

Читает stocks.csv.
Резолвит баркоды в chrtId через каталог карточек.
Сравнивает остатки с фактическими на WB.
Отправляет расхождения, по одному товару за запрос.
Повторяет это каждую минуту (SYNC_INTERVAL_SECONDS).
Несколько вещей стоит знать до запуска:

Адреса в .env. В логе видно, что сервис ходит на marketplace-api.essentq.ru. Это тестовый контур из задания, а не боевой WB. Проверьте .env и убедитесь, что там нужные адреса.
Пустой или отсутствующий CSV. Тогда остатки обнуляются по всем товарам. Так требует задание.
Холодный старт. Совпадающие остатки повторно не отправляются. Уходят только расхождения.
Чтобы сначала проверить без записи, запустите ./wbstocks -selfcheck. Он проверяет доступность адресов и находит склад, остатки не отправляет. Полной «сухой» отправки без записи в сервисе нет, потому что -once делает настоящий проход.

проверка осуществляется go run ./wbstocks -selfcheck ?
Почти. Путь должен быть ./cmd/wbstocks, а флаг передаётся после него:


go run ./cmd/wbstocks -selfcheck
./wbstocks в моём примере выше был именем собранного бинарника. Для go run его нужно заменить на ./cmd/wbstocks.

Для проверки WB_WAREHOUSE_ID не обязателен. Проверка покажет статус по каждому из трёх адресов (OK или FAIL) и найдёт склады. Остатки она не отправляет.

в тх сказано о каком складе речь? может быть в обоих складах нужно синковать остатки ?
Bash
IN
cat ЗАДАНИЕ.md; grep -niE "склад|warehouse" DECISIONS.md plan-razrabotki.md research-wb-stocks.md | head -30

OUT
# Тестовое задание, часть 1: сервис остатков для Wildberries

## Зачем

Мы продаём на Wildberries со своего склада (FBS). Остатки на WB сейчас обновляет менеджер руками. Он не успевает, и мы продаём то, чего на складе уже нет. Нужен небольшой сервис, который делает это сам.

## Что должен делать сервис

1. Раз в минуту читать файл `stocks.csv` из папки обмена. Его выгружает наша складская программа, в нём две колонки: баркод и остаток. Пример настоящей выгрузки приложен.
2. Передавать остатки на Wildberries через официальный API продавца.
3. Каждый товар обновлять отдельным запросом: так сразу видно, на каком товаре случилась ошибка.
4. Остатки на WB всегда должны быть актуальными, задержка недопустима.
5. Если файла нет или он пустой, обнулять остатки по всем товарам, чтобы не продать лишнего.
6. Если WB ответил ошибкой, повторять запрос, пока он не пройдёт.
7. Писать подробный лог: каждый запрос и ответ целиком.
8. Сделать страницу, где видно, когда был последний проход, сколько товаров обновлено и что не прошло.

Товаров у нас около трёх тысяч.

## Условия

- Срок — 3 дня, до 05.12.2026 17:36 MSK. Ориентир по работе — примерно полдня.
- Claude использовать можно и нужно. Работаешь у себя, в отдельной папке и отдельном проекте Claude.
- Работаем в учебном WB: он свой у каждого кандидата, там лежат наши товары и наш склад. Методы и ответы — как в документации WB (dev.wildberries.ru). Токен придёт в чате. Боевого доступа нет и не будет. Адреса API:
  - контент — `https://content-api.essentq.ru`;
  - маркетплейс — `https://marketplace-api.essentq.ru`;
  - общие методы — `https://common-api.essentq.ru`.
- В учебном WB меняй только остатки. Карточки, склады и заказы не создавай и не трогай.
- Адреса API и токен должны задаваться настройкой: перед сдачей бот попросит нажать «Проверка» и запустить сервис на один проход.
- Вопросы можно задавать в чат в любое время, я на связи.

## Что сдать

1. Архив zip с папкой `.git`, до 20 МБ: пришли его боту после «Проверки». Сервис запускается одной командой. После сдачи запись в учебный WB закрыта. Обновлённый архив можно прислать в течение суток — в отчёт пойдёт последний.
2. `README`: как запустить, что сделано, что не сделано и почему. Если сервис при первом запуске может остановиться и ждать подтверждения — напиши, как его дать.
3. Выгрузка сессий Claude, как есть.

Что дальше: после сдачи — вторая часть задания, второй раунд на 1 час 15 минут подряд. Потом — один общий созвон на 30–40 минут: запустим сервис и поговорим о решениях.
DECISIONS.md:40:WB-API различает временные проблемы (409 — склад занят, 429 — лимит,
DECISIONS.md:52:401/403/404 — фатальная проблема конфигурации (неверный токен/склад),
plan-razrabotki.md:9:Пытался дернуть `common-api.essentq.ru/ping`, `.../api/v1/seller-info`, `marketplace-api.essentq.ru/ping`, `.../api/v3/warehouses` токеном из `.env` — и из облачной сессии, и через мост до твоего Mac. Оба канала упираются в прокси с allowlist по хостам: `HTTP 403 host is not on the allow list / blocked-by-allowlist`. essentq.ru туда не входит.
plan-razrabotki.md:15:Из официальной доки (раздел Marketplace / Seller Warehouses Inventory):
plan-razrabotki.md:17:- **Лимит: 300 запросов в минуту на ВСЕ методы категории Marketplace, на один аккаунт продавца** — это один общий бюджет на остатки + заказы + склады вместе, не 300 именно на обновление остатков.
plan-razrabotki.md:18:- **PUT `/api/v3/stocks/{warehouseId}`** (обновление) технически принимает массив из **1..1000 позиций за один запрос**, но по решению ниже мы это сознательно не используем для записи — ТЗ прямо требует один запрос на товар ради видимости ошибок по конкретной позиции, и батчинг с этим требованием прямо конфликтует. Это ограничение касается именно обновления; **чтение остатков батчами не запрещено ТЗ и используется** — см. п.2.
plan-razrabotki.md:19:- **Конкурентные запросы к одному и тому же складу сериализуются сервером.** Если склад уже обрабатывает предыдущий запрос (update/delete), следующий параллельный запрос к нему получает **409 "The store is processing"** с рекомендацией подождать пару секунд и повторить. Это из релиз-ноута WB (действует с 30.04.2025).
plan-razrabotki.md:22:**Следствие, которое никуда не девается и с батчингом, и без него:** у нас один склад (FBS со своего склада) и общий лимит 300 запросов/мин на аккаунт. Значит при 3000 товарах и правиле «один товар — один запрос» физически нельзя обновить все 3000 позиций за одну минуту ни при каком размере пула воркеров — упираемся в лимит аккаунта, а не в число горутин. Это не повод уходить от «один запрос — один товар» (см. п.2), это как раз тот случай пониженной пропускной способности, под который и просит спроектировать сервис акцептанс-критерий.
plan-razrabotki.md:31:- Это заменяет прежнюю логику «ориентируемся на то, что мы сами когда-то успешно отправили» на сверку с реальным состоянием склада — она же автоматически закрывает ограничение из п.6/7.2 (тихий 204 на невалидный товар в поэлементном режиме): если PUT был «успешным», но фактический остаток не изменился, следующее чтение остатков перед циклом это обнаружит и вернёт товар в приоритет 1.
plan-razrabotki.md:43:4. **Конкурентность воркеров — не 40-60.** Один склад → сериализация на стороне WB (409 при параллельных запросах к нему). Воркеры нужны не ради параллелизма к одному складу, а для конвейера (готовить следующий запрос, пока предыдущий в полёте) и быстрого бэкоффа/ретрая на 409/5xx. Разумный старт — 1-3 одновременных запроса в полёте, дальше адаптировать по факту (как и задумывалось, просто с другим потолком).
plan-razrabotki.md:63:4. **Лимит батча для чтения остатков** (метод получения остатков по `/api/v3/stocks/{warehouseId}`) — подтверждено, что PUT принимает 1..1000 позиций, но для чтения (которое теперь используется перед каждым циклом для расстановки приоритетов, см. п.2) тот же лимит батча явно не подтверждён — свериться при реализации.
plan-razrabotki.md:69:Главное — не код, а **понимание**, как рационально закрыть обновление всех элементов файла при разной пропускной способности сервера: при "узком" лимите (300/мин, один склад) — через приоритетную очередь (п.2), где устаревшие и ранее неудачные позиции всегда идут впереди свежих, а полный проход растягивается на несколько минут вместо одной; при более высокой пропускной способности (если п.1 покажет лимиты выше ожидаемых) — та же очередь просто быстрее долистывает приоритет 2, без переписывания архитектуры.
plan-razrabotki.md:80:- Реальный достижимый потолок — это минимум из: (а) лимита токен-бакета аккаунта, и (б) 1/RTT, если конкурентность к одному складу на практике ограничена последовательной обработкой (п.1, 409 при параллельных запросах к одному складу). При малом RTT до учебного контура даже последовательная отправка может давать больше 300/мин без какой-либо параллельности — это предстоит обнаружить эмпирически при реализации, а не предполагать заранее.
plan-razrabotki.md:86:По официальной доке (общая таблица кодов + специфика метода остатков склада продавца):
plan-razrabotki.md:94:| 404 Not found | неверный адрес запроса (URL/warehouseId/домен) | это про конфиг, не про товар → **стоп + алерт конфигурации**, не ретрай по товару |
plan-razrabotki.md:95:| 409 | по общей таблице — "данные не соответствуют ограничениям сервиса"; для складов конкретно — "склад уже обрабатывает предыдущий запрос", подождать и повторить; списывается как 5 запросов с лимита | ретраится, остаётся в приоритете 1, бэкофф жёстче обычного |
plan-razrabotki.md:101:**Важное ограничение API, принято без обхода:** для метода обновления остатков документация прямо говорит, что при невалидном/непривязанном к складу идентификаторе товара ответ всё равно будет 204 (успех), а остаток просто не обновится — отдельного кода для этого случая нет. Это значит, что по коду ответа невалидный товар **не отличить** от случая, когда всё действительно прошло успешно. Решение: не вводить отдельную сверку/перечитывание остатков под этот случай — система работает по общей классификации кодов из таблицы выше (204 трактуется как успех, статус в UI — соответствующий), это принятое и задокументированное ограничение API, а не баг сервиса.
plan-razrabotki.md:108:4. **Холодный старт** → смягчается правкой из п.2: раз приоритет теперь определяется сверкой факта (чтение остатков у WB) с файлом, а не локальной памятью об отправках, на первом же проходе товары, чей фактический остаток у WB уже совпадает с файлом (например, остался от предыдущего запуска сервиса), сразу попадут в приоритет 2 и не будут отправляться повторно — в худшем случае (если на складе WB вообще пусто/не совпадает ни один) всё ещё все 3000 в приоритете 1, это по-прежнему ок, ожидаемая первичная синхронизация.
plan-razrabotki.md:116:- **В батч-режиме статус каждого товара определяется отдельно**, т.к. батч-ответ (204) не даёт построчной детализации (п.6): после отправки батча делаем **верификацию** — вызываем метод получения остатков (`POST /api/v3/stocks/{warehouseId}` с телом `skus` из этого батча), сравниваем вернувшийся остаток с тем, что отправляли, и по каждому товару выставляем статус «обновился» / «не обновился».
research-wb-stocks.md:27:- **Обнуление при отсутствии/пустоте файла — опасное правило.** Временный сбой чтения (сетевой диск, гонка записи со стороны складской программы) обнулит все 3000 позиций разом и собьёт продажи сильнее, чем устаревшие остатки. Стоит: читать файл атомарно (temp-file + rename, либо проверка стабильности размера/mtime перед чтением), и не нулить моментально при первом же "файла нет" — например, зануление только после N подряд неудачных проходов, с явным алертом.
В ТЗ не сказано, какой именно склад нужен. Там есть только фраза «наш склад»: «там лежат наши товары и наш склад», в единственном числе. В stocks.csv две колонки, баркод и остаток, без привязки к складу, так что файл на этот вопрос тоже не отвечает.

Из этого вытекает следующее:

Что говорит ТЗ. Один склад («продаём со своего склада»). Поэтому план и сервис построены под один склад. Сервис умеет определять его сам, но только если склад ровно один.
Что в вашем учебном WB. Там два склада: «Склад Химки» (891995) и «Основной склад» (743542). Это не совпадает с описанием в ТЗ. Возможно, один склад создан для проверки, как сервис ведёт себя при неоднозначности.
Синкать в оба нельзя. Файл один, остаток в нём один. Если отправить его на оба склада, суммарный остаток на WB удвоится, и вы будете продавать товар, которого нет. Это ровно та проблема, ради которой сервис и затевался.
Что учебный WB разрешает менять. В ТЗ сказано: «меняй только остатки, склады не трогай».
Рекомендация такая: не гадать, а задать вопрос в чат задания, как там и предлагается («Вопросы можно задавать в чат в любое время»). Например: «В учебном WB два склада, Химки и Основной. Остатки из stocks.csv относятся к какому?» До ответа можно поставить WB_WAREHOUSE_ID=743542 («Основной склад») и работать с ним. Это моё предположение, подтверждения нет.

Если выяснится, что файл действительно описывает оба склада, понадобятся изменения в коде (например, второй файл или колонка со складом). Сейчас этого в сервисе нет.

ЗАДАНИЕ.md
в ui добавь индикатор времени. и синка, нужно понимать когда стартует минута чтения файла и очередь приоритетов что бы видеть в реальном времени динамику приоритеов 1 и 2
Bash
IN
ls internal/webui internal/syncengine && wc -l internal/webui/* internal/syncengine/engine.go && grep -n "type Status" -A40 internal/syncengine/*.go | head -80

OUT
internal/syncengine:
dispatch_test.go
engine_test.go
engine.go
plan_cases_test.go
race_test.go
selfcheck_test.go
testserver_test.go

internal/webui:
webui_test.go
webui.go
     189 internal/webui/webui_test.go
     347 internal/webui/webui.go
     666 internal/syncengine/engine.go
    1202 total
internal/syncengine/engine.go:42:type Status struct {
internal/syncengine/engine.go-43-	Halted             bool
internal/syncengine/engine.go-44-	HaltReason         string
internal/syncengine/engine.go-45-	LastTickAt         time.Time
internal/syncengine/engine.go-46-	LastTickDuration   time.Duration
internal/syncengine/engine.go-47-	Counts             queue.Counts
internal/syncengine/engine.go-48-	AchievedPerMinute  float64
internal/syncengine/engine.go-49-	ConcurrencyLimit   int
internal/syncengine/engine.go-50-	SyncMode           config.SyncMode
internal/syncengine/engine.go-51-	WarehouseID        int64
internal/syncengine/engine.go-52-	CatalogLastRefresh time.Time
internal/syncengine/engine.go-53-	CatalogLastError   string
internal/syncengine/engine.go-54-	CSVStatus          string
internal/syncengine/engine.go-55-	CSVSkipped         []csvsource.SkippedRow
internal/syncengine/engine.go-56-}
internal/syncengine/engine.go-57-
internal/syncengine/engine.go-58-// Engine ties every package together into the running service.
internal/syncengine/engine.go-59-type Engine struct {
internal/syncengine/engine.go-60-	cfg       config.Config
internal/syncengine/engine.go-61-	q         *queue.Queue
internal/syncengine/engine.go-62-	cat       *catalog.Catalog
internal/syncengine/engine.go-63-	client    *wbclient.Client
internal/syncengine/engine.go-64-	rate      *ratecontrol.Controller
internal/syncengine/engine.go-65-	logger    Logger
internal/syncengine/engine.go-66-	statePath string
internal/syncengine/engine.go-67-
internal/syncengine/engine.go-68-	tickMu sync.Mutex
internal/syncengine/engine.go-69-
internal/syncengine/engine.go-70-	mu          sync.Mutex
internal/syncengine/engine.go-71-	halted      bool
internal/syncengine/engine.go-72-	haltReason  string
internal/syncengine/engine.go-73-	warehouseID int64
internal/syncengine/engine.go-74-	syncMode    config.SyncMode
internal/syncengine/engine.go-75-
internal/syncengine/engine.go-76-	lastTickAt       time.Time
internal/syncengine/engine.go-77-	lastTickDuration time.Duration
internal/syncengine/engine.go-78-	csvStatus        string
internal/syncengine/engine.go-79-	csvSkipped       []csvsource.SkippedRow
internal/syncengine/engine.go-80-
internal/syncengine/engine.go-81-	// testHookBeforeReconcile, if set, runs synchronously right before a
internal/syncengine/engine.go-82-	// tick calls queue.Reconcile. It exists only so tests can make a tick
Bash Read internal/webui/webui.go, read internal/syncengine/engine.go, and 1 more
IN
cat internal/webui/webui.go; sed -n 85,225p internal/syncengine/engine.go; sed -n 1,80p internal/webui/webui_test.go

OUT
// Package webui is the minimal HTML status/log viewer the assignment asks
// for: "страница, где видно, когда был последний проход, сколько товаров
// обновлено и что не прошло", with two tabs (Остатки и статус / Логи),
// search, a sync-mode toggle, and the "Проверка" self-check button.
package webui

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"wbstocks/internal/config"
	"wbstocks/internal/queue"
	"wbstocks/internal/syncengine"
)

// Provider is everything the UI needs from the running engine. Keeping it
// as a narrow interface (rather than depending on *syncengine.Engine
// directly) lets these handlers be tested without a real WB backend.
type Provider interface {
	Status() syncengine.Status
	Items() []queue.Item
	SelfCheck(ctx context.Context) []syncengine.CheckResult
	SetSyncMode(mode config.SyncMode) error
}

// Handler serves the whole UI.
type Handler struct {
	p       Provider
	logPath string
	mux     *http.ServeMux
}

// New builds a Handler. logPath is read fresh on every /logs request (it
// may rotate underneath this process).
func New(p Provider, logPath string) *Handler {
	h := &Handler{p: p, logPath: logPath, mux: http.NewServeMux()}
	h.mux.HandleFunc("/", h.handleRoot)
	h.mux.HandleFunc("/status", h.handleStatus)
	h.mux.HandleFunc("/status/mode", h.handleSetMode)
	h.mux.HandleFunc("/status/selfcheck", h.handleSelfCheck)
	h.mux.HandleFunc("/logs", h.handleLogs)
	return h
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/status", http.StatusSeeOther)
}

type statusPageData struct {
	Status         syncengine.Status
	Items          []queue.Item
	AttentionItems []queue.Item
	Query          string
	SelfCheck      []syncengine.CheckResult
	HasSelfCheck   bool
}

func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	h.renderStatus(w, q, nil, false)
}

func (h *Handler) renderStatus(w http.ResponseWriter, query string, selfCheck []syncengine.CheckResult, hasSelfCheck bool) {
	st := h.p.Status()
	all := h.p.Items()

	var visible, attention []queue.Item
	needle := strings.ToLower(query)
	for _, it := range all {
		if it.Attention {
			attention = append(attention, it)
		}
		if needle == "" || strings.Contains(strings.ToLower(it.Barcode), needle) {
			if !it.Attention {
				visible = append(visible, it)
			}
		}
	}
	sort.Slice(visible, func(i, j int) bool {
		if visible[i].Priority != visible[j].Priority {
			return visible[i].Priority < visible[j].Priority
		}
		return visible[i].Barcode < visible[j].Barcode
	})
	sort.Slice(attention, func(i, j int) bool { return attention[i].Barcode < attention[j].Barcode })

	data := statusPageData{
		Status:         st,
		Items:          visible,
		AttentionItems: attention,
		Query:          query,
		SelfCheck:      selfCheck,
		HasSelfCheck:   hasSelfCheck,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := statusTmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *Handler) handleSetMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
		return
	}
	mode := config.SyncMode(r.FormValue("mode"))
	if err := h.p.SetSyncMode(mode); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/status", http.StatusSeeOther)
}

func (h *Handler) handleSelfCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	results := h.p.SelfCheck(ctx)
	h.renderStatus(w, "", results, true)
}

func (h *Handler) handleLogs(w http.ResponseWriter, r *http.Request) {
	const tailBytes = 128 << 10 // last 128 KiB is plenty to see recent exchanges
	tail, err := readTail(h.logPath, tailBytes)
	data := logsPageData{
		LogPath: h.logPath,
		Content: tail,
	}
	if err != nil {
		data.Note = "Файл лога пока не создан — сервис ещё не выполнил ни одного запроса к WB."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := logsTmpl.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type logsPageData struct {
	LogPath string
	Content string
	Note    string
}

// readTail returns (up to) the last maxBytes of the file at path.
func readTail(path string, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	offset := int64(0)
	if size > maxBytes {
		offset = size - maxBytes
	}
	buf := make([]byte, size-offset)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return "", err
	}
	return string(buf), nil
}

func statusLabel(it queue.Item) string {
	switch {
	case it.Attention:
		return "требует внимания"
	case it.InFlight:
		return "отправляется"
	case it.Priority == 2:
		return "синхронизировано"
	case it.LastHTTPStatus != 0:
		return fmt.Sprintf("повтор (HTTP %d)", it.LastHTTPStatus)
	default:
		return "ожидает отправки"
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Format("2006-01-02 15:04:05")
}

func formatDuration(d time.Duration) string {
	if d == 0 {
		return "—"
	}
	return d.Round(time.Millisecond).String()
}

var funcMap = template.FuncMap{
	"statusLabel":    statusLabel,
	"formatTime":     formatTime,
	"formatDuration": formatDuration,
}

const layoutCSS = `
body{font-family:system-ui,sans-serif;margin:0;padding:0;background:#f7f7f8;color:#1a1a1a}
header{background:#1a1a2e;color:#fff;padding:12px 20px}
header a{color:#cfd8ff;text-decoration:none;margin-right:16px;font-weight:600}
header a.active{color:#fff;text-decoration:underline}
main{padding:20px;max-width:1100px;margin:0 auto}
table{border-collapse:collapse;width:100%;background:#fff;margin:12px 0}
th,td{border:1px solid #ddd;padding:6px 10px;text-align:left;font-size:14px}
th{background:#eee}
.banner-halt{background:#ffe0e0;border:1px solid #cc0000;color:#660000;padding:10px;margin-bottom:12px;border-radius:4px}
.summary{display:flex;flex-wrap:wrap;gap:16px;margin-bottom:16px}
.summary div{background:#fff;border:1px solid #ddd;border-radius:6px;padding:8px 14px}
.summary b{display:block;font-size:20px}
form.inline{display:inline}
input[type=text]{padding:6px;border:1px solid #ccc;border-radius:4px}
button{padding:6px 12px;border:1px solid #333;background:#fff;border-radius:4px;cursor:pointer}
button:hover{background:#eee}
.ok{color:#116611}
.fail{color:#aa0000}
pre{background:#111;color:#ddd;padding:12px;overflow:auto;max-height:70vh;font-size:12px}
`

var statusTmpl = template.Must(template.New("status").Funcs(funcMap).Parse(`<!DOCTYPE html>
<html lang="ru"><head><meta charset="utf-8"><title>WB остатки — статус</title>
<style>` + layoutCSS + `</style></head><body>
<header>
  <a href="/status" class="active">Остатки и статус</a>
  <a href="/logs">Логи</a>
</header>
<main>
{{if .Status.Halted}}<div class="banner-halt"><b>Синхронизация остановлена.</b> {{.Status.HaltReason}}</div>{{end}}

<div class="summary">
  <div>Последний проход<br><b>{{formatTime .Status.LastTickAt}}</b></div>
  <div>Длительность прохода<br><b>{{formatDuration .Status.LastTickDuration}}</b></div>
  <div>Всего товаров<br><b>{{.Status.Counts.Total}}</b></div>
  <div>Приоритет 1 (нужна отправка)<br><b>{{.Status.Counts.Priority1}}</b></div>
  <div>Приоритет 2 (синхронизировано)<br><b>{{.Status.Counts.Priority2}}</b></div>
  <div>Требует внимания<br><b>{{.Status.Counts.Attention}}</b></div>
  <div>В полёте сейчас<br><b>{{.Status.Counts.InFlight}}</b></div>
  <div>Лимит одновременных запросов<br><b>{{.Status.ConcurrencyLimit}}</b></div>
  <div>Фактическая скорость, шт/мин<br><b>{{printf "%.0f" .Status.AchievedPerMinute}}</b></div>
  <div>Склад<br><b>{{.Status.WarehouseID}}</b></div>
  <div>Каталог (баркод→chrtId) обновлён<br><b>{{formatTime .Status.CatalogLastRefresh}}</b></div>
  <div>CSV статус<br><b>{{.Status.CSVStatus}}</b></div>
</div>

<form class="inline" method="post" action="/status/mode">
  Режим синка:
  <select name="mode">
    <option value="single" {{if eq .Status.SyncMode "single"}}selected{{end}}>поэлементно (по умолчанию)</option>
    <option value="batch" {{if eq .Status.SyncMode "batch"}}selected{{end}}>батчами (резервный)</option>
  </select>
  <button type="submit">Применить</button>
</form>

<form class="inline" method="post" action="/status/selfcheck">
  <button type="submit">Проверка</button>
</form>

{{if .HasSelfCheck}}
<table>
  <tr><th>Проверка</th><th>Результат</th><th>Подробности</th></tr>
  {{range .SelfCheck}}
  <tr><td>{{.Name}}</td><td class="{{if .OK}}ok{{else}}fail{{end}}">{{if .OK}}OK{{else}}ОШИБКА{{end}}</td><td>{{.Detail}}</td></tr>
  {{end}}
</table>
{{end}}

{{if .Status.CSVSkipped}}
<p><b>Пропущенные строки CSV:</b></p>
<table>
  <tr><th>Строка</th><th>Содержимое</th><th>Причина</th></tr>
  {{range .Status.CSVSkipped}}
  <tr><td>{{.Line}}</td><td>{{.Raw}}</td><td>{{.Reason}}</td></tr>
  {{end}}
</table>
{{end}}

{{if .AttentionItems}}
<h3>Требует внимания</h3>
<table>
  <tr><th>Баркод</th><th>Требуется</th><th>Причина</th><th>Обновлено</th></tr>
  {{range .AttentionItems}}
  <tr><td>{{.Barcode}}</td><td>{{.Desired}}</td><td>{{.AttentionReason}}</td><td>{{formatTime .UpdatedAt}}</td></tr>
  {{end}}
</table>
{{end}}

<h3>Остатки</h3>
<form method="get" action="/status">
  <input type="text" name="q" placeholder="поиск по баркоду" value="{{.Query}}">
  <button type="submit">Найти</button>
</form>
<table>
  <tr><th>Баркод</th><th>chrtId</th><th>Требуется</th><th>Факт у WB</th><th>Статус</th><th>Обновлено</th></tr>
  {{range .Items}}
  <tr>
    <td>{{.Barcode}}</td>
    <td>{{.ChrtID}}</td>
    <td>{{.Desired}}</td>
    <td>{{if .HasActual}}{{.Actual}}{{else}}—{{end}}</td>
    <td>{{statusLabel .}}</td>
    <td>{{formatTime .UpdatedAt}}</td>
  </tr>
  {{end}}
</table>
</main>
</body></html>`))

var logsTmpl = template.Must(template.New("logs").Funcs(funcMap).Parse(`<!DOCTYPE html>
<html lang="ru"><head><meta charset="utf-8"><title>WB остатки — логи</title>
<style>` + layoutCSS + `</style></head><body>
<header>
  <a href="/status">Остатки и статус</a>
  <a href="/logs" class="active">Логи</a>
</header>
<main>
<p>Файл: {{.LogPath}} (показан хвост, последние ~128 КБ)</p>
<form method="get" action="/logs"><button type="submit">Обновить</button></form>
{{if .Note}}<p>{{.Note}}</p>{{end}}
<pre>{{.Content}}</pre>
</main>
</body></html>`))
	testHookBeforeReconcile func()
}

// New wires an Engine from its already-constructed dependencies.
func New(cfg config.Config, q *queue.Queue, cat *catalog.Catalog, client *wbclient.Client, rate *ratecontrol.Controller, logger Logger, statePath string) *Engine {
	return &Engine{
		cfg:         cfg,
		q:           q,
		cat:         cat,
		client:      client,
		rate:        rate,
		logger:      logger,
		statePath:   statePath,
		warehouseID: cfg.WarehouseID,
		syncMode:    cfg.SyncMode,
		csvStatus:   "unknown",
	}
}

// --- warehouse ---

// ResolveWarehouseID sets the warehouse to operate on: the configured
// value, or, if none was configured (WarehouseID == 0), the seller's sole
// warehouse. Ambiguity (zero or more than one) is a startup error — this is
// exactly the kind of "can't be undone, could reasonably go either way"
// choice a human should make via WB_WAREHOUSE_ID, not a guess.
func (e *Engine) ResolveWarehouseID(ctx context.Context) error {
	configured := e.cfg.WarehouseID
	if configured != 0 {
		e.setWarehouseID(configured)
		return nil
	}
	whs, res, err := e.client.GetWarehouses(ctx)
	if err != nil {
		return fmt.Errorf("syncengine: list warehouses: %w", err)
	}
	if res.Class != wbclient.ClassSuccess {
		return fmt.Errorf("syncengine: list warehouses: HTTP %d: %s", res.HTTPStatus, res.Message)
	}
	if len(whs) != 1 {
		return fmt.Errorf("syncengine: WB_WAREHOUSE_ID is not set and %d warehouses were found (need exactly 1 to auto-detect); set WB_WAREHOUSE_ID explicitly", len(whs))
	}
	e.setWarehouseID(whs[0].ID)
	e.logger.Infof("auto-detected warehouse id %d (%s)", whs[0].ID, whs[0].Name)
	return nil
}

func (e *Engine) setWarehouseID(id int64) {
	e.mu.Lock()
	e.warehouseID = id
	e.mu.Unlock()
}

// WarehouseID returns the warehouse currently in use.
func (e *Engine) WarehouseID() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.warehouseID
}

// --- halt (401/403/404 per plan section 6) ---

func (e *Engine) setHalted(reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.halted {
		return // keep the first reason; it's the one that matters
	}
	e.halted = true
	e.haltReason = reason
	e.logger.Errorf("SYNC HALTED: %s", reason)
}

// Halted reports whether the engine has stopped dispatching due to a
// config-level problem (bad token, blocked access, wrong URL), and why.
func (e *Engine) Halted() (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.halted, e.haltReason
}

// --- sync mode (runtime-togglable from the UI, default single-item) ---

// CurrentSyncMode returns the mode currently in effect.
func (e *Engine) CurrentSyncMode() config.SyncMode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.syncMode
}

// SetSyncMode switches between per-item (default, required by the
// assignment) and batch (manual fallback, plan section 8) sending.
func (e *Engine) SetSyncMode(mode config.SyncMode) error {
	if mode != config.SyncModeSingle && mode != config.SyncModeBatch {
		return fmt.Errorf("syncengine: unknown sync mode %q", mode)
	}
	e.mu.Lock()
	e.syncMode = mode
	e.mu.Unlock()
	e.logger.Infof("sync mode switched to %s", mode)
	return nil
}

// --- status / self-check ---

// Items returns a snapshot of every tracked product, for the status page's
// table and search. Safe to call from any goroutine.
func (e *Engine) Items() []queue.Item {
	return e.q.Snapshot()
}

// Status returns a snapshot for the web UI.
func (e *Engine) Status() Status {
	e.mu.Lock()
	s := Status{
		Halted:           e.halted,
		HaltReason:       e.haltReason,
		LastTickAt:       e.lastTickAt,
		LastTickDuration: e.lastTickDuration,
		ConcurrencyLimit: e.rate.Limit(),
		SyncMode:         e.syncMode,
		WarehouseID:      e.warehouseID,
		CSVStatus:        e.csvStatus,
		CSVSkipped:       append([]csvsource.SkippedRow(nil), e.csvSkipped...),
	}
	e.mu.Unlock()

	s.Counts = e.q.Counts()
	s.AchievedPerMinute = e.rate.AchievedPerMinute(time.Now())
	s.CatalogLastRefresh = e.cat.LastRefresh()
	if err := e.cat.LastError(); err != nil {
		s.CatalogLastError = err.Error()
	}
	return s
}

// SelfCheck is the "Проверка" step the assignment requires before
// accepting a submission: a live round-trip to all three configured API
// addresses with the configured token.
func (e *Engine) SelfCheck(ctx context.Context) []CheckResult {
	var out []CheckResult
package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wbstocks/internal/config"
	"wbstocks/internal/queue"
	"wbstocks/internal/syncengine"
)

type fakeProvider struct {
	status       syncengine.Status
	items        []queue.Item
	selfCheck    []syncengine.CheckResult
	setModeCalls []config.SyncMode
	setModeErr   error
}

func (f *fakeProvider) Status() syncengine.Status                              { return f.status }
func (f *fakeProvider) Items() []queue.Item                                    { return f.items }
func (f *fakeProvider) SelfCheck(ctx context.Context) []syncengine.CheckResult { return f.selfCheck }
func (f *fakeProvider) SetSyncMode(mode config.SyncMode) error {
	f.setModeCalls = append(f.setModeCalls, mode)
	return f.setModeErr
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func postForm(t *testing.T, h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStatusPage_ShowsSummaryAndTabs(t *testing.T) {
	p := &fakeProvider{status: syncengine.Status{
		SyncMode:          config.SyncModeSingle,
		ConcurrencyLimit:  4,
		AchievedPerMinute: 12,
		LastTickAt:        time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Counts:            queue.Counts{Total: 3, Priority1: 1, Priority2: 2},
	}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	rec := get(t, h, "/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Остатки и статус", "Логи", "2026-01-02"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
}

func TestStatusPage_HaltedBannerShown(t *testing.T) {
	p := &fakeProvider{status: syncengine.Status{Halted: true, HaltReason: "401 Unauthorized"}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	body := get(t, h, "/status").Body.String()
	if !strings.Contains(body, "401 Unauthorized") {
		t.Errorf("halt reason not shown: %s", body)
Bash
IN
grep -n "func (e \*Engine)" internal/syncengine/engine.go; grep -n "func (e \*Engine) Run(" -A60 internal/syncengine/engine.go; grep -n "lastTickAt" internal/syncengine/engine.go; grep -n "SyncInterval" internal/config/config.go | head -3

OUT
111:func (e *Engine) ResolveWarehouseID(ctx context.Context) error {
132:func (e *Engine) setWarehouseID(id int64) {
139:func (e *Engine) WarehouseID() int64 {
147:func (e *Engine) setHalted(reason string) {
160:func (e *Engine) Halted() (bool, string) {
169:func (e *Engine) CurrentSyncMode() config.SyncMode {
177:func (e *Engine) SetSyncMode(mode config.SyncMode) error {
192:func (e *Engine) Items() []queue.Item {
197:func (e *Engine) Status() Status {
224:func (e *Engine) SelfCheck(ctx context.Context) []CheckResult {
258:func (e *Engine) tick(ctx context.Context) error {
274:func (e *Engine) doTick(ctx context.Context) error {
363:func (e *Engine) setCSVStatus(status string, skipped []csvsource.SkippedRow) {
370:func (e *Engine) persistState() {
396:func (e *Engine) dispatchOne(ctx context.Context) {
404:func (e *Engine) dispatchOneSingle(ctx context.Context) {
419:func (e *Engine) finishSingle(job queue.Job, now time.Time, res wbclient.Response) {
437:func (e *Engine) dispatchOneBatch(ctx context.Context) {
498:func (e *Engine) collectBatch(ctx context.Context, max int) []queue.Job {
524:func (e *Engine) waitForSlot(ctx context.Context) bool {
545:func (e *Engine) worker(ctx context.Context) {
567:func (e *Engine) RunOnce(ctx context.Context) error {
622:func (e *Engine) Run(ctx context.Context) error {
622:func (e *Engine) Run(ctx context.Context) error {
623-	if err := e.ResolveWarehouseID(ctx); err != nil {
624-		return err
625-	}
626-	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
627-		e.logger.Errorf("initial catalog refresh: %v", err)
628-	}
629-	if err := e.tick(ctx); err != nil {
630-		e.logger.Errorf("initial tick: %v", err)
631-	}
632-
633-	var wg sync.WaitGroup
634-	workers := e.cfg.MaxInFlightCeiling
635-	if workers < 1 {
636-		workers = 1
637-	}
638-	for i := 0; i < workers; i++ {
639-		wg.Add(1)
640-		go func() {
641-			defer wg.Done()
642-			e.worker(ctx)
643-		}()
644-	}
645-
646-	syncTicker := time.NewTicker(e.cfg.SyncInterval)
647-	defer syncTicker.Stop()
648-	catalogTicker := time.NewTicker(e.cfg.CatalogRefreshInterval)
649-	defer catalogTicker.Stop()
650-
651-	for {
652-		select {
653-		case <-ctx.Done():
654-			wg.Wait()
655-			return nil
656-		case <-syncTicker.C:
657-			if err := e.tick(ctx); err != nil {
658-				e.logger.Errorf("tick: %v", err)
659-			}
660-		case <-catalogTicker.C:
661-			if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
662-				e.logger.Errorf("catalog refresh: %v", err)
663-			}
664-		}
665-	}
666-}
76:	lastTickAt       time.Time
202:		LastTickAt:       e.lastTickAt,
268:	e.lastTickAt = start
53:	SyncInterval           time.Duration
93:		SyncInterval:           60 * time.Second,
168:	cfg.SyncInterval = durationSecondsOr("SYNC_INTERVAL_SECONDS", cfg.SyncInterval)
Bash
IN
sed -n 255,300p internal/syncengine/engine.go; grep -n "Status()" internal/syncengine/engine_test.go | head -5; grep -n "^func Test" internal/syncengine/engine_test.go | head -8

OUT
// finished), this call logs and returns immediately rather than running
// concurrently with it — the race this guards against is explicit in
// research-wb-stocks.md ("параллельные запуски").
func (e *Engine) tick(ctx context.Context) error {
	if !e.tickMu.TryLock() {
		e.logger.Infof("tick skipped: a previous tick is still running")
		return nil
	}
	defer e.tickMu.Unlock()

	start := time.Now()
	err := e.doTick(ctx)
	e.mu.Lock()
	e.lastTickAt = start
	e.lastTickDuration = time.Since(start)
	e.mu.Unlock()
	return err
}

func (e *Engine) doTick(ctx context.Context) error {
	desired := map[string]int64{}
	csvRes, err := csvsource.Read(e.cfg.StocksCSVPath)
	switch {
	case err == nil:
		for _, it := range csvRes.Items {
			desired[it.Barcode] = it.Qty
		}
		e.setCSVStatus("ok", csvRes.Skipped)
		if len(csvRes.Skipped) > 0 {
			e.logger.Errorf("csv: skipped %d malformed row(s)", len(csvRes.Skipped))
		}
	case errors.Is(err, csvsource.ErrEmptyOrMissing):
		e.logger.Infof("stocks file missing or empty: zeroing every previously known item")
		e.setCSVStatus("missing_or_empty", nil)
		// desired stays empty: Reconcile's "missing from file -> 0" rule
		// does the rest, uniformly with a single disappearing row.
	default:
		e.logger.Errorf("csv read error: %v (keeping previous priorities for this tick)", err)
		e.setCSVStatus("read_error", nil)
		return err
	}

	// Actual stock must be (re)read for every barcode we might need to
	// compare, including ones no longer in the file (they still need the
	// zero-rule comparison) — see plan section 2.
	known := make(map[string]struct{}, len(desired))
247:	status := e.Status()
135:func TestResolveWarehouseID_UsesConfiguredValue(t *testing.T) {
146:func TestResolveWarehouseID_AutoDetectsSingleWarehouse(t *testing.T) {
160:func TestResolveWarehouseID_AmbiguousWarehouses_Errors(t *testing.T) {
171:func TestTick_FormsPrioritiesFromCSVAndActualStock(t *testing.T) {
205:func TestTick_UnresolvedBarcode_BecomesAttention(t *testing.T) {
220:func TestTick_MissingCSV_ZeroesPreviouslyKnownItems(t *testing.T) {
253:func TestTick_ReadErrorDoesNotZeroExistingItems(t *testing.T) {
284:func TestTick_FatalDuringStockRead_Halts(t *testing.T) {
Bash
IN
sed -n 55,134p internal/syncengine/engine_test.go; sed -n 171,204p internal/syncengine/engine_test.go; grep -n "testHookBeforeReconcile" internal/syncengine/*.go

OUT
func writeCSV(t *testing.T, dir string, content string) string {
	t.Helper()
	p := filepath.Join(dir, "stocks.csv")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	return p
}

func testConfig(t *testing.T, srv string, csvPath string) config.Config {
	t.Helper()
	dir := t.TempDir()
	return config.Config{
		WBToken:                "test-token",
		ContentAPIBase:         srv,
		MarketplaceAPIBase:     srv,
		CommonAPIBase:          srv,
		WarehouseID:            555,
		StocksCSVPath:          csvPath,
		HTTPAddr:               ":0",
		StateFilePath:          filepath.Join(dir, "state.json"),
		LogFilePath:            filepath.Join(dir, "wb.log"),
		SyncInterval:           50 * time.Millisecond,
		CatalogRefreshInterval: time.Hour, // tests trigger refresh explicitly unless noted
		HTTPRequestTimeout:     2 * time.Second,
		SyncMode:               config.SyncModeSingle,
		StartInFlight:          2,
		MinInFlight:            1,
		MaxInFlightCeiling:     8,
		StocksReadBatchSize:    1000,
		ContentPageSize:        100,
	}
}

// buildEngineAtPath wires a real Engine against a fakeWB-backed httptest
// server, reading the CSV from an already-prepared path.
func buildEngineAtPath(t *testing.T, fw *fakeWB, csvPath string) (*Engine, *httptest.Server) {
	t.Helper()
	srv := fw.server()
	t.Cleanup(srv.Close)

	cfg := testConfig(t, srv.URL, csvPath)

	q := queue.New()
	cat := catalog.New()
	client := wbclient.New(wbclient.Config{
		Token:              cfg.WBToken,
		ContentAPIBase:     cfg.ContentAPIBase,
		MarketplaceAPIBase: cfg.MarketplaceAPIBase,
		CommonAPIBase:      cfg.CommonAPIBase,
		HTTPClient:         srv.Client(),
		RequestTimeout:     cfg.HTTPRequestTimeout,
	})
	rate := ratecontrol.New(ratecontrol.Config{Start: cfg.StartInFlight, Min: cfg.MinInFlight, Max: cfg.MaxInFlightCeiling, GrowEvery: 3})
	logger := &testLogger{}

	e := New(cfg, q, cat, client, rate, logger, cfg.StateFilePath)
	return e, srv
}

// buildEngine wires a real Engine against a fakeWB-backed httptest server,
// writing csvContent to a fresh temp file first.
func buildEngine(t *testing.T, fw *fakeWB, csvContent string) (*Engine, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	csvPath := writeCSV(t, dir, csvContent)
	return buildEngineAtPath(t, fw, csvPath)
}

// brokenAuthServer returns the URL of a server that answers every request
// with 401, simulating an expired/invalid token.
func brokenAuthServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestTick_FormsPrioritiesFromCSVAndActualStock(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{
		{nmID: 1, chrtID: 100, skus: []string{"111"}},
		{nmID: 2, chrtID: 200, skus: []string{"222"}},
	}
	fw.setActual(100, 3)  // mismatched: CSV wants 10
	fw.setActual(200, 20) // matches CSV

	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n222;20\n")
	ctx := context.Background()
	if err := e.ResolveWarehouseID(ctx); err != nil {
		t.Fatalf("resolve warehouse: %v", err)
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		t.Fatalf("catalog refresh: %v", err)
	}
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}

	snap := e.q.Snapshot()
	byBarcode := map[string]queue.Item{}
	for _, it := range snap {
		byBarcode[it.Barcode] = it
	}
	if byBarcode["111"].Priority != 1 {
		t.Errorf("111: got priority %d, want 1 (mismatched)", byBarcode["111"].Priority)
	}
	if byBarcode["222"].Priority != 2 {
		t.Errorf("222: got priority %d, want 2 (already matches)", byBarcode["222"].Priority)
	}
}

internal/syncengine/engine_test.go:318:	e.testHookBeforeReconcile = func() {
internal/syncengine/engine.go:81:	// testHookBeforeReconcile, if set, runs synchronously right before a
internal/syncengine/engine.go:85:	testHookBeforeReconcile func()
internal/syncengine/engine.go:354:	if e.testHookBeforeReconcile != nil {
internal/syncengine/engine.go:355:		e.testHookBeforeReconcile()
Сначала пишу тесты: движок должен отдавать интервал синка, время следующего чтения и признак прохода, а UI — JSON-эндпоинт и часы.
Bash
IN
cat >> internal/syncengine/engine_test.go <<'EOF'

func TestStatus_ExposesSyncIntervalAndTickInProgress(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	ctx := context.Background()
	if err := e.ResolveWarehouseID(ctx); err != nil {
		t.Fatalf("resolve warehouse: %v", err)
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		t.Fatalf("catalog refresh: %v", err)
	}

	if got := e.Status().SyncInterval; got != e.cfg.SyncInterval {
		t.Errorf("SyncInterval = %v, want %v", got, e.cfg.SyncInterval)
	}
	if e.Status().TickInProgress {
		t.Error("TickInProgress true before any tick")
	}

	var during Status
	e.testHookBeforeReconcile = func() { during = e.Status() }
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if !during.TickInProgress {
		t.Error("TickInProgress false while a tick is running")
	}
	if during.TickStartedAt.IsZero() {
		t.Error("TickStartedAt zero while a tick is running")
	}
	if e.Status().TickInProgress {
		t.Error("TickInProgress still true after the tick finished")
	}
}

func TestStatus_NextTickAtScheduledByRun(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	e.cfg.SyncInterval = 300 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	deadline := time.Now().Add(2 * time.Second)
	for e.Status().NextTickAt.IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("NextTickAt never set by Run")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !e.Status().NextTickAt.After(time.Now().Add(-time.Second)) {
		t.Errorf("NextTickAt = %v looks stale", e.Status().NextTickAt)
	}
}
EOF
cat >> internal/webui/webui_test.go <<'EOF'

func TestLiveEndpoint_ReturnsTimingAndPriorityCounts(t *testing.T) {
	next := time.Now().Add(42 * time.Second)
	p := &fakeProvider{status: syncengine.Status{
		SyncInterval: 60 * time.Second,
		NextTickAt:   next,
		Counts:       queue.Counts{Total: 5, Priority1: 3, Priority2: 2, InFlight: 1, Attention: 0},
	}}
	h := New(p, filepath.Join(t.TempDir(), "wb.log"))

	rec := get(t, h, "/status/live")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("bad json: %v\n%s", err, rec.Body.String())
	}
	for key, want := range map[string]float64{"priority1": 3, "priority2": 2, "inFlight": 1, "total": 5, "intervalMs": 60000} {
		if got[key] != want {
			t.Errorf("%s = %v, want %v", key, got[key], want)
		}
	}
	for _, key := range []string{"serverNowMs", "nextTickMs", "tickInProgress", "lastTickMs"} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing key %q in %s", key, rec.Body.String())
		}
	}
	if int64(got["nextTickMs"].(float64)) != next.UnixMilli() {
		t.Errorf("nextTickMs = %v, want %d", got["nextTickMs"], next.UnixMilli())
	}
}

func TestStatusPage_HasLiveClockAndPriorityChart(t *testing.T) {
	h := New(&fakeProvider{}, filepath.Join(t.TempDir(), "wb.log"))
	body := get(t, h, "/status").Body.String()
	for _, want := range []string{`id="clock"`, `id="countdown"`, `id="chart"`, "/status/live"} {
		if !strings.Contains(body, want) {
			t.Errorf("status page missing %q", want)
		}
	}
}
EOF
sed -i '' 's#^import (#import (\n\t"encoding/json"#' internal/webui/webui_test.go
gofmt -w internal && go test ./internal/syncengine ./internal/webui 2>&1 | head -20

OUT
# wbstocks/internal/syncengine [wbstocks/internal/syncengine.test]
internal/syncengine/engine_test.go:378:23: e.Status().SyncInterval undefined (type Status has no field or method SyncInterval)
internal/syncengine/engine_test.go:381:16: e.Status().TickInProgress undefined (type Status has no field or method TickInProgress)
internal/syncengine/engine_test.go:390:13: during.TickInProgress undefined (type Status has no field or method TickInProgress)
internal/syncengine/engine_test.go:393:12: during.TickStartedAt undefined (type Status has no field or method TickStartedAt)
internal/syncengine/engine_test.go:396:16: e.Status().TickInProgress undefined (type Status has no field or method TickInProgress)
internal/syncengine/engine_test.go:413:17: e.Status().NextTickAt undefined (type Status has no field or method NextTickAt)
internal/syncengine/engine_test.go:419:17: e.Status().NextTickAt undefined (type Status has no field or method NextTickAt)
internal/syncengine/engine_test.go:420:54: e.Status().NextTickAt undefined (type Status has no field or method NextTickAt)
# wbstocks/internal/webui [wbstocks/internal/webui.test]
internal/webui/webui_test.go:195:3: unknown field SyncInterval in struct literal of type syncengine.Status
internal/webui/webui_test.go:196:3: unknown field NextTickAt in struct literal of type syncengine.Status
FAIL	wbstocks/internal/syncengine [build failed]
FAIL	wbstocks/internal/webui [build failed]
FAIL
[This command modified 1 file you've previously read: internal/webui/webui_test.go. Call Read before editing.]
Тесты падают как и должны. Теперь реализация в движке.

Bash
IN
python3 - <<'EOF'
p='internal/syncengine/engine.go'
s=open(p).read()
s=s.replace("""	LastTickDuration   time.Duration
	Counts ""","""	LastTickDuration   time.Duration
	TickInProgress     bool      // a CSV->WB reconcile pass is running right now
	TickStartedAt      time.Time // start of the running pass (zero when idle)
	NextTickAt         time.Time // when the scheduler will read the CSV next
	SyncInterval       time.Duration
	Counts """,1)
s=s.replace("""	lastTickDuration time.Duration
	csvStatus ""","""	lastTickDuration time.Duration
	tickInProgress   bool
	tickStartedAt    time.Time
	nextTickAt       time.Time
	csvStatus """,1)
s=s.replace("""	start := time.Now()
	err := e.doTick(ctx)
	e.mu.Lock()
	e.lastTickAt = start
""","""	start := time.Now()
	e.mu.Lock()
	e.tickInProgress = true
	e.tickStartedAt = start
	e.mu.Unlock()
	err := e.doTick(ctx)
	e.mu.Lock()
	e.tickInProgress = false
	e.tickStartedAt = time.Time{}
	e.lastTickAt = start
""",1)
s=s.replace("""		LastTickDuration: e.lastTickDuration,
		ConcurrencyLimit""","""		LastTickDuration: e.lastTickDuration,
		TickInProgress:   e.tickInProgress,
		TickStartedAt:    e.tickStartedAt,
		NextTickAt:       e.nextTickAt,
		SyncInterval:     e.cfg.SyncInterval,
		ConcurrencyLimit""",1)
s=s.replace("""func (e *Engine) tick(ctx""","""func (e *Engine) setNextTickAt(t time.Time) {
	e.mu.Lock()
	e.nextTickAt = t
	e.mu.Unlock()
}

func (e *Engine) tick(ctx""",1)
s=s.replace("""	syncTicker := time.NewTicker(e.cfg.SyncInterval)
	defer syncTicker.Stop()""","""	syncTicker := time.NewTicker(e.cfg.SyncInterval)
	defer syncTicker.Stop()
	e.setNextTickAt(time.Now().Add(e.cfg.SyncInterval))""",1)
s=s.replace("""		case <-syncTicker.C:
			if err""","""		case <-syncTicker.C:
			e.setNextTickAt(time.Now().Add(e.cfg.SyncInterval))
			if err""",1)
open(p,'w').write(s)
EOF
gofmt -l internal; go build ./... 

OUT
(Bash completed with no output)
Bash
IN
grep -n "func (e \*Engine) setNextTickAt" -B12 internal/syncengine/engine.go | head -30

OUT
257-	}
258-	return out
259-}
260-
261-// --- tick: CSV -> catalog resolve -> actual read -> reconcile ---
262-
263-// tick runs exactly one reconciliation cycle. Overlapping calls are
264-// refused rather than queued: if the previous tick is still running when
265-// this one is invoked (e.g. the ticker fired again before a slow cycle
266-// finished), this call logs and returns immediately rather than running
267-// concurrently with it — the race this guards against is explicit in
268-// research-wb-stocks.md ("параллельные запуски").
269:func (e *Engine) setNextTickAt(t time.Time) {
Комментарий к tick съехал на новую функцию — исправляю порядок, потом делаю UI.

Bash
IN
python3 - <<'EOF'
p='internal/syncengine/engine.go'
s=open(p).read()
fn="""func (e *Engine) setNextTickAt(t time.Time) {
	e.mu.Lock()
	e.nextTickAt = t
	e.mu.Unlock()
}

"""
s=s.replace(fn,"",1)
s=s.replace("// tick runs exactly one reconciliation cycle.", fn+"// tick runs exactly one reconciliation cycle.",1)
open(p,'w').write(s)

p='internal/webui/webui.go'
s=open(p).read()
s=s.replace('import (\n\t"context"\n','import (\n\t"context"\n\t"encoding/json"\n',1)
s=s.replace('''	h.mux.HandleFunc("/status/selfcheck"''','''	h.mux.HandleFunc("/status/live", h.handleLive)
	h.mux.HandleFunc("/status/selfcheck"''',1)
s=s.replace('''func (h *Handler) handleSetMode''','''// handleLive serves the small JSON document the status page polls every
// second: server clock, schedule of the next CSV read and the live
// priority counters. Times are unix-ms so the browser never has to parse
// the server's time zone, and serverNowMs lets it correct for clock skew.
func (h *Handler) handleLive(w http.ResponseWriter, r *http.Request) {
	st := h.p.Status()
	ms := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.UnixMilli()
	}
	out := map[string]any{
		"serverNowMs":    time.Now().UnixMilli(),
		"intervalMs":     st.SyncInterval.Milliseconds(),
		"nextTickMs":     ms(st.NextTickAt),
		"lastTickMs":     ms(st.LastTickAt),
		"tickStartedMs":  ms(st.TickStartedAt),
		"tickInProgress": st.TickInProgress,
		"halted":         st.Halted,
		"total":          st.Counts.Total,
		"priority1":      st.Counts.Priority1,
		"priority2":      st.Counts.Priority2,
		"inFlight":       st.Counts.InFlight,
		"attention":      st.Counts.Attention,
		"perMinute":      st.AchievedPerMinute,
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

func (h *Handler) handleSetMode''',1)

s=s.replace('''pre{background''','''.live{display:flex;flex-wrap:wrap;gap:16px;align-items:stretch;margin-bottom:16px}
.live>div{background:#fff;border:1px solid #ddd;border-radius:6px;padding:10px 14px}
.live .big{font-size:26px;font-weight:700;font-variant-numeric:tabular-nums}
.bar{height:8px;background:#e5e5ea;border-radius:4px;overflow:hidden;margin-top:6px;width:240px}
.bar>i{display:block;height:100%;width:0;background:#3b6df0}
.reading .bar>i{background:#e08a00}
.lg{font-size:12px;color:#555}
.lg span{display:inline-block;width:10px;height:10px;border-radius:2px;margin:0 4px 0 10px}
#chart{background:#fff;border:1px solid #ddd;border-radius:6px;width:100%;height:150px;display:block}
pre{background''',1)

live='''
<div class="live" id="live">
  <div>Время сейчас<br><span class="big" id="clock">--:--:--</span></div>
  <div id="tickbox">Чтение CSV (раз в <span id="intv">—</span>)<br>
    <span class="big" id="countdown">—</span>
    <div class="lg" id="tickstate">ожидание данных…</div>
    <div class="bar"><i id="bar"></i></div>
  </div>
  <div>Приоритет 1 сейчас<br><span class="big" id="p1" style="color:#d33">—</span></div>
  <div>Приоритет 2 сейчас<br><span class="big" id="p2" style="color:#1a8a3a">—</span></div>
  <div>В полёте<br><span class="big" id="inflight">—</span></div>
</div>
<p class="lg" style="margin:0 0 4px">Динамика очереди (последние ~5 минут)
  <span style="background:#d33"></span>приоритет 1
  <span style="background:#1a8a3a"></span>приоритет 2
  <span style="background:#999;width:2px;height:10px"></span>чтение CSV</p>
<canvas id="chart" width="1100" height="150"></canvas>
<script>
(function(){
  var skew=0, last=null, hist=[], ticks=[], MAXPTS=300;
  var $=function(id){return document.getElementById(id)};
  function pad(n){return (n<10?'0':'')+n}
  function now(){return Date.now()+skew}
  function fmtDur(ms){var s=Math.max(0,Math.round(ms/1000));return s>=60?Math.floor(s/60)+' мин '+(s%60)+' с':s+' с'}
  function draw(){
    var c=$('chart'),g=c.getContext('2d'),W=c.width,H=c.height,L=36,B=16;
    g.clearRect(0,0,W,H);
    if(hist.length<2){g.fillStyle='#888';g.font='13px system-ui';g.fillText('накапливаю точки…',L+10,H/2);return}
    var t1=now(),t0=t1-MAXPTS*1000,max=1;
    hist.forEach(function(p){max=Math.max(max,p.p1,p.p2)});
    var X=function(t){return L+(t-t0)/(t1-t0)*(W-L-6)},Y=function(v){return H-B-v/max*(H-B-8)};
    g.strokeStyle='#eee';g.fillStyle='#888';g.font='11px system-ui';
    [0,.5,1].forEach(function(f){var v=Math.round(max*f),y=Y(v);g.beginPath();g.moveTo(L,y);g.lineTo(W,y);g.stroke();g.fillText(v,2,y+4)});
    g.strokeStyle='#999';g.setLineDash([3,3]);
    ticks.forEach(function(t){if(t<t0)return;g.beginPath();g.moveTo(X(t),4);g.lineTo(X(t),H-B);g.stroke()});
    g.setLineDash([]);
    [['p1','#d33'],['p2','#1a8a3a']].forEach(function(s){
      g.strokeStyle=s[1];g.lineWidth=2;g.beginPath();var f=true;
      hist.forEach(function(p){if(p.t<t0)return;var x=X(p.t),y=Y(p[s[0]]);if(f){g.moveTo(x,y);f=false}else g.lineTo(x,y)});
      g.stroke();
    });
    g.lineWidth=1;
  }
  function render(){
    var d=new Date(now());
    $('clock').textContent=pad(d.getHours())+':'+pad(d.getMinutes())+':'+pad(d.getSeconds());
    if(!last)return;
    $('intv').textContent=fmtDur(last.intervalMs);
    var box=$('tickbox');
    if(last.halted){$('countdown').textContent='остановлен';$('tickstate').textContent='синхронизация остановлена';$('bar').style.width='0';return}
    if(last.tickInProgress){
      box.className='reading';
      $('countdown').textContent='идёт чтение';
      $('tickstate').textContent='проход начался '+fmtDur(now()-last.tickStartedMs)+' назад';
      $('bar').style.width='100%';
    }else if(last.nextTickMs){
      box.className='';
      var left=last.nextTickMs-now();
      $('countdown').textContent=left>0?'через '+fmtDur(left):'сейчас…';
      $('tickstate').textContent='следующее чтение в '+new Date(last.nextTickMs).toLocaleTimeString('ru-RU');
      var frac=last.intervalMs?1-Math.min(1,Math.max(0,left/last.intervalMs)):0;
      $('bar').style.width=(frac*100)+'%';
    }else{$('countdown').textContent='—';$('tickstate').textContent='планировщик ещё не запущен'}
  }
  function poll(){
    fetch('/status/live',{cache:'no-store'}).then(function(r){return r.json()}).then(function(j){
      skew=j.serverNowMs-Date.now();
      if(last&&j.tickStartedMs&&j.tickStartedMs!==last.tickStartedMs)ticks.push(j.tickStartedMs);
      if(last&&!last.tickInProgress&&j.lastTickMs&&j.lastTickMs!==last.lastTickMs&&!j.tickInProgress)ticks.push(j.lastTickMs);
      last=j;
      $('p1').textContent=j.priority1;$('p2').textContent=j.priority2;$('inflight').textContent=j.inFlight;
      hist.push({t:j.serverNowMs,p1:j.priority1,p2:j.priority2});
      if(hist.length>MAXPTS)hist.shift();
      if(ticks.length>20)ticks.shift();
      draw();
    }).catch(function(){$('tickstate').textContent='нет связи с сервисом'});
  }
  setInterval(render,250);setInterval(poll,1000);poll();render();
})();
</script>
'''
s=s.replace('''<div class="summary">
  <div>Последний проход''',live+'''
<div class="summary">
  <div>Последний проход''',1)
open(p,'w').write(s)
EOF
gofmt -w . && go vet ./... && go test ./... -race 2>&1 | tail -20

OUT
?   	wbstocks/cmd/wbstocks	[no test files]
ok  	wbstocks/internal/applog	1.297s
ok  	wbstocks/internal/catalog	1.276s
ok  	wbstocks/internal/config	1.267s
ok  	wbstocks/internal/csvsource	1.270s
ok  	wbstocks/internal/envfile	1.269s
ok  	wbstocks/internal/queue	1.665s
ok  	wbstocks/internal/ratecontrol	1.273s
ok  	wbstocks/internal/state	1.274s
ok  	wbstocks/internal/syncengine	3.651s
ok  	wbstocks/internal/wbclient	1.300s
ok  	wbstocks/internal/webui	1.323s
Я добавил на страницу /status блок с часами, обратным отсчётом до чтения CSV и графиком очереди. В браузере я его не открывал. Прогнал gofmt, go vet и go test ./... -race, всё проходит, включая новые тесты на оба эндпоинта.

Что появилось в верхней части страницы:

Часы. Текущее время обновляется каждые 250 мс. Оно подстроено под часы сервера, так что расхождение с часами компьютера не мешает.
Чтение CSV. Показывает «через N с» до следующего чтения и время, на которое оно назначено, плюс полосу прогресса минуты. Пока идёт проход, вместо отсчёта написано «идёт чтение» и сколько он уже длится. При остановке синхронизации написано «остановлен».
Приоритеты. Крупные счётчики «Приоритет 1», «Приоритет 2» и «В полёте» обновляются раз в секунду без перезагрузки страницы.
График. Красная линия — приоритет 1, зелёная — приоритет 2, окно примерно 5 минут. Серые пунктирные вертикали отмечают старты чтения CSV, так что видно, как очередь реагирует на каждую минуту.
Что изменилось в коде:

Движок (internal/syncengine/engine.go). В Status добавились NextTickAt, TickInProgress, TickStartedAt и SyncInterval. Следующий тик ставится по расписанию планировщика, а не считается как «последний + интервал», поэтому на отсчёт не влияет длительность прохода.
Новый эндпоинт /status/live в internal/webui/webui.go. Он отдаёт JSON, который страница опрашивает раз в секунду.
Ограничения:

История графика. Она копится в браузере. После перезагрузки страницы график начинается заново.
Старые плитки. Плитки «Приоритет 1/2» в старой сводке ниже по-прежнему обновляются только при перезагрузке. Живые значения теперь в новом блоке сверху.
Запуск. Для запуска всё ещё нужен WB_WAREHOUSE_ID в .env. Без него сервис завершается, и отсчёт показывать нечему.
.env
при чтении одного и тоже файла приоритеты 1 и 2 перестали меняться. стабильны из минуты в минуту, значит ли это что уже все что могло синканулось ? или просто еще не до всего дошла очередь
Bash
IN
curl -s localhost:8080/status/live; echo; grep -E '^(WB_WAREHOUSE_ID|SYNC_|HTTP_ADDR|STATE)' .env; ls -la data; grep -c "" data/wbstocks.log; grep -E "\[(INFO|ERROR)\]" data/wbstocks.log | tail -15

OUT
{"attention":125,"halted":false,"inFlight":64,"intervalMs":60000,"lastTickMs":1796455586294,"nextTickMs":1796455646294,"perMinute":4,"priority1":1800,"priority2":1105,"serverNowMs":1796455589528,"tickInProgress":false,"tickStartedMs":0,"total":3030}

WB_WAREHOUSE_ID=743542
STATE_FILE_PATH=./data/state.json
HTTP_ADDR=:8080
SYNC_INTERVAL_SECONDS=60
SYNC_MODE=single
total 4224
drwxr-xr-x   4 tim  staff      128 Dec  5 10:26 .
drwxr-xr-x@ 18 tim  staff      576 Dec  5 09:38 ..
-rw-------   1 tim  staff  1363915 Dec  5 10:26 state.json
-rw-r--r--   1 tim  staff   774543 Dec  5 10:26 wbstocks.log
989
2026-12-05T10:23:26.307656+03:00 [ERROR] csv: skipped 5 malformed row(s)
2026-12-05T10:23:26.640173+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:23:26.745071+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:24:26.300077+03:00 [ERROR] csv: skipped 5 malformed row(s)
2026-12-05T10:24:26.417941+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:24:26.526357+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:24:26.632204+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:25:26.300729+03:00 [ERROR] csv: skipped 5 malformed row(s)
2026-12-05T10:25:26.428769+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:25:26.534361+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:25:26.643159+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:26:26.298529+03:00 [ERROR] csv: skipped 5 malformed row(s)
2026-12-05T10:26:26.405488+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:26:26.52624+03:00 [ERROR] read actual stocks: HTTP 429: 
2026-12-05T10:26:26.631232+03:00 [ERROR] read actual stocks: HTTP 429:
Bash
IN
L=data/wbstocks.log; echo PUT: $(grep -c "^=== .* PUT " $L); echo POST: $(grep -c "^=== .* POST " $L); grep -E "^--- response: " $L | awk '{print $3}' | sort | uniq -c; echo; grep -E "^(X-Ratelimit|Retry-After|X-Ratelimit-Retry)" $L | sort | uniq -c | sort -rn | head -12; grep -B3 -A14 "response: 429" $L | tail -30

OUT
PUT: 21
POST: 21
  18 200
   9 204
  25 429

  25 X-Ratelimit-Limit: 1
  19 X-Ratelimit-Remaining: 0
  12 X-Ratelimit-Retry: 1
  12 X-Ratelimit-Reset: 1
   4 X-Ratelimit-Retry: 60
   4 X-Ratelimit-Reset: 60
   3 X-Ratelimit-Retry: 6
   3 X-Ratelimit-Retry: 2
   3 X-Ratelimit-Retry: 11
   3 X-Ratelimit-Reset: 6
   3 X-Ratelimit-Reset: 2
   3 X-Ratelimit-Reset: 11
Server: uvicorn
Via: 1.1 Caddy
X-Ratelimit-Limit: 1
X-Ratelimit-Reset: 11
X-Request-Id: d155da5a643e4c4e84b6536e56545b17
Content-Length: 252
Alt-Svc: h3=":443"; ma=2592000
Content-Type: application/problem+json
--- response body:
{"title":"too many requests","detail":"limited by marketplace: banned for repeated 429","code":"","requestId":"d155da5a643e4c4e84b6536e56545b17","origin":"ag-marketplace","status":429,"statusText":"Too Many Requests","timestamp":"2026-12-05T07:26:26Z"}
2026-12-05T10:26:26.52624+03:00 [ERROR] read actual stocks: HTTP 429: 
--
Content-Type: application/json
--- request body:
{"chrtIds":[992105934,759630277,464817305,397049536,707551668,449942804,725156400,469546850,333053206,701837654,983971483,334755839,664891680,749623679,765190414,482663509,542577093,182108810,738825060,780981459,226304888,112136976,267342220,954665989,582325733,460361208,705178815,532748719,477388635,846579697,910294423,529065099,648934487,703429620,739139086,208683472,262224193,574358238,193494785,216056082,880487399,933380931,843077333,638474195,878850501,941921305,808300831,118927101,175047722,568879553,699224412,641036573,341644560,366330428,228456468,640234098,766529995,936918482,309963049,874548712,420273770,325463857,173176777,367615265,759312939,679509304,401367604,550931645,203593945,168902256,281777495,939630947,725970352,408254346,390822517,202116773,951598565,229552624,488486878,171559883,439246907,767648771,675132875,434087494,674644552,434007174,366950255,221075713,609345927,280490738,223045671,557608670,212814049,197242500,846531309,193585235,776105629,991573518,182675901,792459746,573452571,976396742,893147129,364449158,835013786,355622371,233868747,221891491,755083960,700453346,517171711,913071021,530323571,476699468,665166000,243670361,409523078,135663607,832807295,953948625,195959623,355639589,320832295,146218642,227346090,111209446,869810065,498965878,424613925,862893518,142898767,268464616,101942079,509864825,530579572,972646683,591425965,603684639,945033929,267032572,405473567,751672954,710262324,523907861,890896466,677931052,576248940,365940877,302718454,759525361,939657339,983961780,533710444,893309851,123229854,519193887,113292762,876418671,191663725,962207234,603887190,519277649,902463734,304557938,670728130,679025888,601204562,994667845,817119538,431358212,583639403,838490410,165827207,791586465,848002838,385628155,560880234,328963214,317651145,281674792,793036344,524580278,683490690,313995716,238026841,313669814,782156639,836392426,601342085,270801511,693880139,367378246,492415615,173438470,943627296,691985780,703706042,344237382,539861405,583782113,165612432,443431696,907250472,441864239,498428304,101619871,690721321,813528665,955148141,642977415,985896349,366851856,823224215,352255557,592455874,587522220,498829394,700063910,808221587,774421857,127634056,846002773,322596384,745104721,368760015,902999246,173926560,888616383,256377714,903758633,416244765,747978929,524734320,394226941,246707556,216517354,199865887,308272526,845148202,236079566,269359513,850936308,902768366,557184237,225398611,249488077,563008534,426360262,230132120,618573159,738936637,208787559,147704518,490171981,178325403,149135918,926629805,545917634,606355704,846188310,501680982,914525272,931955728,229651879,869850907,797173373,933007653,445095871,931496350,888052265,694310004,907936328,766215469,172121626,961878822,476676026,932755120,990450932,893143518,935766576,860520550,941971185,814255903,580558490,247927922,353650368,341120217,533530165,950737818,143363374,369844077,461641979,109003444,493044858,175072619,585968268,844668280,636753365,224084750,586626932,760044728,181622755,465689848,128898099,953859702,453818140,766200188,922647124,500587515,124287258,885154139,325228148,622522317,812541580,812967488,925374449,619588310,333313031,430960026,671382681,347510850,638915853,368015473,186888406,395344919,775251972,593413806,793627437,140210135,171548753,230950501,447644419,130926701,960231779,287483646,336213122,931669437,951915516,560975302,337787430,632491195,753443353,731329133,232327954,851386267,375640860,411855292,874586696,871769020,446666912,616774254,752475055,914402737,570124624,623218571,891617331,218027871,841194214,796213348,902919457,307318949,691260579,239065806,959417270,249562424,100850436,249856391,525920669,736220988,508351965,760354699,375496999,458522425,530343979,640783648,145771419,865249261,686825550,863515410,381617302,411405351,996356227,438752519,212079985,887243138,817105259,455511954,815204188,443205037,566619861,742057633,909563658,658162496,853381092,493672059,391512074,485564473,733740221,761156514,498366715,413966654,353867269,558187700,913643980,666916310,231474307,370387669,673343625,109456287,532881472,585547287,794960143,947819454,582358390,947930623,850877316,113722912,752079102,738119404,186030214,206135549,631278671,469988280,647455360,408117291,846829049,252860883,328292890,439522148,820599349,463320740,546957520,822070746,779833714,609119177,262625144,779975068,566914405,645960504,761850994,201786649,460491351,119497086,195370755,958195801,180056483,466537978,777841727,296594040,207293952,951322755,435025874,905713280,403645525,526128965,167324132,709668565,817219186,540650234,574039049,325059115,508982073,374017083,251662624,620887382,350105695,578328040,376129193,501379365,489934138,127486847,174095476,791648105,113692452,116523831,821418700,348284179,815175605,811781494,456819927,750625202,335260411,614200981,503980285,328408758,573417892,932153875,733514949,509796932,619673883,729680171,140597530,159218699,129902872,337989792,550596635,422755673,457828498,948589468,844994802,913890712,932562943,756704365,976379668,410372074,337004992,261193490,512688841,159315008,414585462,110142867,165656677,508237002,196478829,599990236,673193242,469422881,942133843,380879563,717700993,498419580,181136973,561701060,601739084,175018112,890887394,847837378,999882369,127774836,275198106,663865667,620666459,985678641,550020033,635997320,774781967,457019569,439353216,444901289,718670629,710570299,594506875,308195057,908892802,114464351,687771741,921649690,628163626,926565176,224374266,705700914,184497601,860932859,621957081,538637196,212984623,402983992,184116560,279427487,708159695,747092941,451989213,592636162,193860085,402194133,139157238,536190900,475913915,631976888,354337165,924028149,573119682,537738543,620931811,685834337,578341630,303922080,288011968,290057645,479356635,938238444,693094698,360354941,550663220,726758601,457560570,297521254,796907848,172704984,131285482,361896521,713465119,817465831,838407291,495849097,263896605,452031758,729316528,120481009,832970283,998063437,953938383,639528283,237145231,980054140,481492808,756267761,693801857,659168711,821358134,262080597,144301681,790297259,804906340,868759505,732099254,818993272,709036166,240579176,200495557,966918335,585166770,324686979,869085149,110767831,121892378,652304273,457708803,920083830,242840127,170702023,341687978,810850345,186131511,218511618,400378040,789735866,522917698,470876220,193881747,217818465,339916039,820234207,316173448,190597882,160396118,689363944,462187768,693249410,476889469,466264326,141481793,417026770,213141485,917036157,726442383,137225109,895324322,588058889,112641106,639070144,601039406,193620817,766005599,677964882,259021225,840937467,578910475,904866033,894043498,297395505,928819647,138187900,318380896,982931241,399306365,258111458,833464827,159267012,253277866,762611830,193895119,128192947,963136208,170420591,580368003,518594736,986229081,402463130,949776643,329442437,475259103,695025443,992522070,112417032,841127301,431221445,606324944,269901975,267338413,957273293,342804594,774262820,667973166,208406399,327347120,940756133,425621412,162117992,389218906,801148482,821469824,598347418,423272590,765566218,103013047,891961372,769900401,255026699,663534475,307475593,697920400,140496375,393318603,381758417,671907918,795661738,730191168,483957164,810498158,417074753,960723433,537855851,939115600,116779540,839320850,210112496,909099364,544781598,586667185,606836088,261094245,639537058,146718332,343059997,866740195,677334232,128776456,598870761,368646555,620187471,553518892,528023156,516948193,222627785,261041321,484938966,625791132,641533693,742175852,388665952,992735349,225048837,873704094,411344772,264519923,717943629,275110774,787970366,265593003,549528870,972606863,454050540,950486796,839980383,288643067,520493775,553628523,833388320,583181239,275021309,944999315,508562724,983554748,734841717,298465978,815775904,809638801,262142428,632611377,578678803,267321546,403509921,476254410,305456093,316655036,277243596,124727201,986685183,634132686,887083889,883439521,449764427,876292061,131167569,342533322,480620301,800102658,120061419,491794646,574116816,955896217,428937861,182532103,936353142,268656317,975821484,251655094,850547721,916420527,312387212,811015021,329573707,105270735,565818412,134765637,874959439,858163333,358697233,687505381,903271433,498668914,469157894,931916834,626200181,555089175,136031926,273275436,821218802,817471732,428517730,604882189,866881346,856496570,501740677,920797850,948691978,623653849,738239311,720701054,700746608,818050674,866116001,378152570,737886737,372674000,244211408,702198844,870620409,426868417,624466035,516256482,448445514,334420197,144364690,369733639,707545798,904300232,374813365,189279948,826171696,818963888,584308252,796902587,749647141]}
--- response: 429 (103.797125ms)
--- response headers:
X-Ratelimit-Limit: 1
X-Ratelimit-Reset: 11
X-Ratelimit-Retry: 11
Content-Length: 252
Alt-Svc: h3=":443"; ma=2592000
Content-Type: application/problem+json
Date: Sat, 05 Dec 2026 07:26:25 GMT
Server: uvicorn
Via: 1.1 Caddy
X-Request-Id: 16df090730934be5bbaa298460cf0e7c
--- response body:
{"title":"too many requests","detail":"limited by marketplace: banned for repeated 429","code":"","requestId":"16df090730934be5bbaa298460cf0e7c","origin":"ag-marketplace","status":429,"statusText":"Too Many Requests","timestamp":"2026-12-05T07:26:26Z"}
2026-12-05T10:26:26.631232+03:00 [ERROR] read actual stocks: HTTP 429:
Нет, это не значит, что всё синкнулось. Очередь стоит из-за лимита WB.

Я посмотрел запущенный сервис и лог:

Очередь не разобрана. Приоритет 1 — 1800 товаров (нужна отправка), приоритет 2 — 1105, «требует внимания» — 125, всего 3030. Фактическая скорость — 4 шт/мин, а полностью закончившийся синк выглядел бы иначе (приоритет 1 около нуля).
WB нас банит. За всё время в логе только 21 PUT на отправку остатков и 25 ответов 429. В теле ответа написано: limited by marketplace: banned for repeated 429. Заголовок X-Ratelimit-Retry просит ждать от 1 до 60 секунд.
Чтение остатков тоже упирается в 429. Каждую минуту сервис пытается прочитать фактические остатки и получает 429 («read actual stocks: HTTP 429»). Без этого чтения он не может переставить товары между приоритетами. Поэтому числа не меняются, хотя сервис работает.
Дополнительно видно, что в логе каждую минуту повторяется csv: skipped 5 malformed row(s). Это пять битых строк в stocks.csv. Они отображаются на странице в блоке «Пропущенные строки CSV» и не причина затора.

Скорее всего, сервис шлёт запросы слишком часто, не дожидается времени из X-Ratelimit-Retry, и каждый новый 429 продлевает бан. Это моя гипотеза по логам. Код обработки 429 я ещё не разбирал, поэтому подтвердить её не могу.

Предлагаю разобрать, как сервис реагирует на 429: соблюдает ли паузу из X-Ratelimit-Retry и для чтения остатков, и для отправки. Если нет, исправлю это тестами вперёд, как принято в проекте. Разбирать?

Пока сервис работает, он, возможно, сам продлевает бан. Если хотите проверить гипотезу, остановите его на минуту-две и запустите снова.

разберись и почини, нужен адаптивный сервис, который учтет ограничения и синканет максимум остатков
Bash
IN
wc -l internal/wbclient/*.go internal/ratecontrol/*.go && cat internal/ratecontrol/ratecontrol.go && grep -n "Retry\|429\|ClassRate\|Header" internal/wbclient/wbclient.go | head -50

OUT
Exit code 1
      30 internal/wbclient/classify_test.go
      61 internal/wbclient/classify.go
     290 internal/wbclient/client_test.go
     409 internal/wbclient/client.go
     149 internal/ratecontrol/aimd_test.go
     176 internal/ratecontrol/aimd.go
    1115 total
cat: internal/ratecontrol/ratecontrol.go: No such file or directory
Bash Read internal/syncengine/engine.go
IN
sed -n 295,380p internal/syncengine/engine.go; sed -n 405,470p internal/syncengine/engine.go; sed -n 535,600p internal/syncengine/engine.go

OUT
}

func (e *Engine) doTick(ctx context.Context) error {
	desired := map[string]int64{}
	csvRes, err := csvsource.Read(e.cfg.StocksCSVPath)
	switch {
	case err == nil:
		for _, it := range csvRes.Items {
			desired[it.Barcode] = it.Qty
		}
		e.setCSVStatus("ok", csvRes.Skipped)
		if len(csvRes.Skipped) > 0 {
			e.logger.Errorf("csv: skipped %d malformed row(s)", len(csvRes.Skipped))
		}
	case errors.Is(err, csvsource.ErrEmptyOrMissing):
		e.logger.Infof("stocks file missing or empty: zeroing every previously known item")
		e.setCSVStatus("missing_or_empty", nil)
		// desired stays empty: Reconcile's "missing from file -> 0" rule
		// does the rest, uniformly with a single disappearing row.
	default:
		e.logger.Errorf("csv read error: %v (keeping previous priorities for this tick)", err)
		e.setCSVStatus("read_error", nil)
		return err
	}

	// Actual stock must be (re)read for every barcode we might need to
	// compare, including ones no longer in the file (they still need the
	// zero-rule comparison) — see plan section 2.
	known := make(map[string]struct{}, len(desired))
	for b := range desired {
		known[b] = struct{}{}
	}
	for _, it := range e.q.Snapshot() {
		known[it.Barcode] = struct{}{}
	}

	catalogSnap := e.cat.Snapshot()
	resolved := make(map[string]int64, len(known))
	chrtToBarcodes := map[int64][]string{}
	for b := range known {
		if id, ok := catalogSnap[b]; ok {
			resolved[b] = id
			chrtToBarcodes[id] = append(chrtToBarcodes[id], b)
		}
	}
	chrtIDs := make([]int64, 0, len(chrtToBarcodes))
	for id := range chrtToBarcodes {
		chrtIDs = append(chrtIDs, id)
	}

	actual := make(map[string]int64, len(known))
	batchSize := e.cfg.StocksReadBatchSize
	if batchSize <= 0 {
		batchSize = 1000
	}
	for i := 0; i < len(chrtIDs); i += batchSize {
		end := i + batchSize
		if end > len(chrtIDs) {
			end = len(chrtIDs)
		}
		chunk := chrtIDs[i:end]
		amounts, res, err := e.client.GetStocks(ctx, e.WarehouseID(), chunk)
		if err != nil {
			e.logger.Errorf("read actual stocks: %v", err)
			continue
		}
		if res.Class == wbclient.ClassFatal {
			reason := fmt.Sprintf("read actual stocks: HTTP %d: %s", res.HTTPStatus, res.Message)
			e.setHalted(reason)
			return errors.New(reason)
		}
		if res.Class != wbclient.ClassSuccess {
			e.logger.Errorf("read actual stocks: HTTP %d: %s", res.HTTPStatus, res.Message)
			continue
		}
		for chrtID, qty := range amounts {
			for _, b := range chrtToBarcodes[chrtID] {
				actual[b] = qty
			}
		}
	}

	if e.testHookBeforeReconcile != nil {
		e.testHookBeforeReconcile()
	}
	e.q.Reconcile(time.Now(), desired, actual, resolved)
		SkippedCSVRows:    st.CSVSkipped,
		Items:             e.q.Snapshot(),
	}
	if err := state.Save(e.statePath, snap); err != nil {
		e.logger.Errorf("persist state: %v", err)
	}
}

// --- dispatch ---

// dispatchOne performs exactly one unit of dispatch work (one single-item
// send, or one batch-send-plus-verify round), according to the currently
// selected sync mode. It blocks briefly waiting for work if the queue is
// empty, bounded by ctx.
func (e *Engine) dispatchOne(ctx context.Context) {
	if e.CurrentSyncMode() == config.SyncModeBatch {
		e.dispatchOneBatch(ctx)
		return
	}
	e.dispatchOneSingle(ctx)
}

func (e *Engine) dispatchOneSingle(ctx context.Context) {
	job, ok := e.q.Next(ctx)
	if !ok {
		return
	}
	if !e.waitForSlot(ctx) {
		e.q.Complete(job, time.Now(), queue.Result{Outcome: queue.OutcomeRetry, Err: ctx.Err()})
		return
	}
	res := e.client.PutStock(ctx, e.WarehouseID(), job.ChrtID, job.SentQty)
	e.rate.Release()
	now := time.Now()
	e.finishSingle(job, now, res)
}

func (e *Engine) finishSingle(job queue.Job, now time.Time, res wbclient.Response) {
	switch res.Class {
	case wbclient.ClassSuccess:
		e.rate.OnSuccess(now)
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeSuccess, HTTPStatus: res.HTTPStatus})
	case wbclient.ClassRetry:
		if res.HTTPStatus == 409 || res.HTTPStatus == 429 {
			e.rate.OnThrottled(now, res.RetryAfter)
		}
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus, Err: messageErr(res.Message)})
	case wbclient.ClassAttention:
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeAttention, HTTPStatus: res.HTTPStatus, AttentionReason: res.Message})
	case wbclient.ClassFatal:
		e.q.Complete(job, now, queue.Result{Outcome: queue.OutcomeRetry, HTTPStatus: res.HTTPStatus})
		e.setHalted(fmt.Sprintf("stock update: HTTP %d: %s", res.HTTPStatus, res.Message))
	}
}

func (e *Engine) dispatchOneBatch(ctx context.Context) {
	jobs := e.collectBatch(ctx, maxBatchItems)
	if len(jobs) == 0 {
		return
	}
	if !e.waitForSlot(ctx) {
		now := time.Now()
		for _, j := range jobs {
			e.q.Complete(j, now, queue.Result{Outcome: queue.OutcomeRetry, Err: ctx.Err()})
		}
		return
	for len(jobs) < max {
		j, ok := e.q.TryNext()
		if !ok {
			break
		}
		jobs = append(jobs, j)
	}
	return jobs
}

// waitForSlot blocks until the rate controller grants a concurrency slot,
// or ctx is done (in which case it returns false and grants nothing).
func (e *Engine) waitForSlot(ctx context.Context) bool {
	for {
		if e.rate.TryAcquire(time.Now()) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func messageErr(msg string) error {
	if msg == "" {
		return nil
	}
	return errors.New(msg)
}

// worker repeatedly dispatches until ctx is done, pausing while halted.
func (e *Engine) worker(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		if halted, _ := e.Halted(); halted {
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		e.dispatchOne(ctx)
	}
}

// --- run modes ---

// RunOnce performs the config-/catalog-/warehouse-setup, exactly one tick,
// and then drains priority 1 completely (or until ctx is done, or the
// engine halts) before returning. This is the service's "один проход" mode.
func (e *Engine) RunOnce(ctx context.Context) error {
	if err := e.ResolveWarehouseID(ctx); err != nil {
		return err
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		e.logger.Errorf("catalog refresh: %v", err)
	}
	if err := e.tick(ctx); err != nil {
		return err
	}
Bash
IN
cat internal/ratecontrol/aimd.go; sed -n 1,61p internal/wbclient/classify.go; grep -n "RetryAfter" -B3 -A10 internal/wbclient/client.go | head -80

OUT
// Package ratecontrol implements the adaptive, congestion-control-style
// concurrency limiter described in plan-razrabotki.md section 5a: ramp the
// number of in-flight requests up while WB keeps answering cleanly, and cut
// it back hard the moment a 429/409 signals the real limit was hit —
// rather than hard-coding an assumed request budget.
package ratecontrol

import (
	"sync"
	"time"
)

// Config bounds and tunes one Controller.
type Config struct {
	Start int // initial concurrency
	Min   int // AIMD will never shrink below this
	Max   int // AIMD will never grow above this (safety ceiling)
	// GrowEvery is how many consecutive successes (since the last
	// adjustment, growth or shrink) it takes to add one more slot.
	GrowEvery int
	// DefaultCooldown is used when a throttle response carries no
	// Retry-After/X-Ratelimit-* hint at all.
	DefaultCooldown time.Duration
}

// Controller is a single AIMD-style concurrency gate plus an achieved-
// throughput counter. Safe for concurrent use.
type Controller struct {
	mu sync.Mutex

	min, max  int
	growEvery int
	defaultCD time.Duration

	limit   int
	current int

	successStreak int
	cooldownUntil time.Time

	// successTimes is a small ring of recent successful-completion
	// timestamps, pruned to the last minute, for the "achieved rate"
	// metric shown on the status page.
	successTimes []time.Time
}

// New builds a Controller from Config, filling in a sensible default
// cooldown and grow rate if left zero.
func New(cfg Config) *Controller {
	if cfg.GrowEvery <= 0 {
		cfg.GrowEvery = 5
	}
	if cfg.DefaultCooldown <= 0 {
		cfg.DefaultCooldown = 2 * time.Second
	}
	start := cfg.Start
	if start < cfg.Min {
		start = cfg.Min
	}
	if start > cfg.Max {
		start = cfg.Max
	}
	return &Controller{
		min:       cfg.Min,
		max:       cfg.Max,
		growEvery: cfg.GrowEvery,
		defaultCD: cfg.DefaultCooldown,
		limit:     start,
	}
}

// TryAcquire reserves one in-flight slot if the current limit isn't
// exhausted and no cooldown is in effect. Every successful call must be
// paired with exactly one Release.
func (c *Controller) TryAcquire(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Before(c.cooldownUntil) {
		return false
	}
	if c.current >= c.limit {
		return false
	}
	c.current++
	return true
}

// Release frees a slot acquired by TryAcquire.
func (c *Controller) Release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current > 0 {
		c.current--
	}
}

// OnSuccess records a successful completion: additive increase bookkeeping
// and the achieved-rate counter. Call this once per 2xx response, after
// Release (or before — order relative to Release doesn't matter).
func (c *Controller) OnSuccess(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.successTimes = append(c.successTimes, now)
	c.pruneLocked(now)

	c.successStreak++
	if c.successStreak >= c.growEvery {
		c.successStreak = 0
		if c.limit < c.max {
			c.limit++
		}
	}
}

// OnThrottled records a 429/409 (or any other explicit rate-limit signal):
// multiplicative decrease of the concurrency limit, and a cooldown window
// before any new request is allowed to start, honoring the server's
// Retry-After/X-Ratelimit-* hint when retryAfter > 0.
func (c *Controller) OnThrottled(now time.Time, retryAfter time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.successStreak = 0
	c.limit = c.limit / 2
	if c.limit < c.min {
		c.limit = c.min
	}

	cd := retryAfter
	if cd <= 0 {
		cd = c.defaultCD
	}
	until := now.Add(cd)
	if until.After(c.cooldownUntil) {
		c.cooldownUntil = until
	}
}

// Limit returns the current concurrency ceiling.
func (c *Controller) Limit() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limit
}

// CooldownUntil returns when the current backoff window ends (zero value
// if none is in effect).
func (c *Controller) CooldownUntil() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cooldownUntil
}

// AchievedPerMinute returns how many successes were recorded in the minute
// up to now — the "real observed throughput" metric plan 5a asks the
// status page to show.
func (c *Controller) AchievedPerMinute(now time.Time) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(now)
	return float64(len(c.successTimes))
}

// pruneLocked drops success timestamps older than one minute. Caller must
// hold c.mu.
func (c *Controller) pruneLocked(now time.Time) {
	cutoff := now.Add(-time.Minute)
	i := 0
	for i < len(c.successTimes) && c.successTimes[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		c.successTimes = append([]time.Time(nil), c.successTimes[i:]...)
	}
}
package wbclient

// Classification buckets an HTTP response from WB per the table in
// plan-razrabotki.md section 6, so the rest of the service only has to
// branch on four outcomes instead of remembering the whole status table.
type Classification int

const (
	// ClassSuccess: 2xx. Treated as success even for 204, which the WB docs
	// say can also mean "item not tied to this warehouse, silently
	// ignored" — an accepted, documented API limitation (plan 6/7.2), not
	// something this service can distinguish from the response alone.
	ClassSuccess Classification = iota
	// ClassRetry: transient — 409 (warehouse busy / rate shape), 429 (rate
	// limit), 5xx (WB unavailable). Stays in priority 1, retried.
	ClassRetry
	// ClassAttention: a durable, per-item problem — 400/422 (bad/
	// contradictory data for this product) or 413 (should never happen at
	// one item per request; if it does, it is our bug, not the product's,
	// but it is just as useless to retry forever). Parked until the
	// product's required quantity changes.
	ClassAttention
	// ClassFatal: 401/403/404 — token, access or configuration problem.
	// Not about any one product; the whole sync must stop.
	ClassFatal
)

func (c Classification) String() string {
	switch c {
	case ClassSuccess:
		return "success"
	case ClassRetry:
		return "retry"
	case ClassAttention:
		return "attention"
	case ClassFatal:
		return "fatal"
	default:
		return "unknown"
	}
}

// Classify maps a raw HTTP status code to a Classification.
func Classify(status int) Classification {
	switch {
	case status >= 200 && status < 300:
		return ClassSuccess
	case status == 401, status == 403, status == 404:
		return ClassFatal
	case status == 409, status == 429:
		return ClassRetry
	case status >= 500:
		return ClassRetry
	case status == 400, status == 413, status == 422:
		return ClassAttention
	default:
		// Unrecognized 4xx: treat conservatively as a per-item problem
		// rather than silently retrying forever or halting the whole sync.
		return ClassAttention
	}
}
95-type Response struct {
96-	HTTPStatus int
97-	Class      Classification
98:	RetryAfter time.Duration // best-effort, 0 if none of the known headers were present
99-	Message    string        // short, human-readable; surfaced on the status page for attention items
100-}
101-
102-// do performs one request, logs it (token masked) and classifies the
103-// response. body may be nil for GET-with-no-body calls (e.g. ping).
104-func (c *Client) do(ctx context.Context, method, url string, body any) (Response, []byte, error) {
105-	var reqBody []byte
106-	var err error
107-	if body != nil {
108-		reqBody, err = json.Marshal(body)
--
153-
154-	class := Classify(resp.StatusCode)
155-	out := Response{HTTPStatus: resp.StatusCode, Class: class}
156:	out.RetryAfter = parseRetryAfter(resp.Header)
157-	if class == ClassAttention || class == ClassFatal {
158-		out.Message = extractMessage(respBody)
159-	}
160-	return out, respBody, nil
161-}
162-
163-func headersString(h http.Header) string {
164-	var b strings.Builder
165-	for k, vs := range h {
166-		for _, v := range vs {
--
177-	return strings.ReplaceAll(s, token, "***MASKED***")
178-}
179-
180:func parseRetryAfter(h http.Header) time.Duration {
181-	for _, key := range []string{"Retry-After", "X-Ratelimit-Retry", "X-Ratelimit-Reset"} {
182-		if v := h.Get(key); v != "" {
183-			if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
184-				return time.Duration(secs) * time.Second
185-			}
186-		}
187-	}
188-	return 0
189-}
190-
Bash
IN
L=data/wbstocks.log; awk '/^=== /{m=$3" "$4} /^--- response: /{print $1,$2,$3,m}' $L | sed 's#https://[^/]*##' | cut -c1-90 | sort | uniq -c | sort -rn | head; echo; grep -n "response: 20" -A8 $L | grep -iE "ratelimit|response:" | head -24; grep -E "^=== " $L | awk '{print $2}' | cut -c1-16 | uniq -c | head -40

OUT
  20 --- response: 429 PUT /api/v3/stocks/743542
  19 --- response: 429 POST /api/v3/stocks/743542
  17 --- response: 204 PUT /api/v3/stocks/743542
   7 --- response: 200 GET /api/v3/warehouses
   6 --- response: 200 POST /content/v2/get/cards/list
   3 --- response: 200 GET /ping
   2 --- response: 200 POST /api/v3/stocks/743542

7:--- response: 200 (689.759875ms)
15-X-Ratelimit-Remaining: 0
26:--- response: 200 (334.721208ms)
32-X-Ratelimit-Remaining: 0
45:--- response: 200 (371.539583ms)
50-X-Ratelimit-Remaining: 0
64:--- response: 200 (323.653959ms)
68-X-Ratelimit-Remaining: 0
83:--- response: 200 (317.330833ms)
89-X-Ratelimit-Remaining: 0
101:--- response: 200 (527.555083ms)
118:--- response: 200 (317.908292ms)
135:--- response: 200 (534.711667ms)
143-X-Ratelimit-Remaining: 96
152:--- response: 200 (103.773708ms)
159-X-Ratelimit-Remaining: 0
170:--- response: 200 (512.4625ms)
175-X-Ratelimit-Remaining: 0
190:--- response: 200 (372.800709ms)
192-X-Ratelimit-Remaining: 4
208:--- response: 200 (115.467042ms)
215-X-Ratelimit-Remaining: 3
226:--- response: 200 (144.29875ms)
229-X-Ratelimit-Remaining: 2
   1 2026-12-05T09:38
   1 2026-12-05T09:39
   3 2026-12-05T09:40
   4 2026-12-05T09:42
   1 2026-12-05T10:21
  11 2026-12-05T10:22
   6 2026-12-05T10:23
  11 2026-12-05T10:24
  11 2026-12-05T10:25
  11 2026-12-05T10:26
  11 2026-12-05T10:27
   3 2026-12-05T10:28
Bash
IN
awk '
/^=== /{ts=substr($2,12,12); m=$3; p=$4; sub(/https:\/\/[^\/]*/,"",p)}
/^--- response: /{st=$3; rl=""}
/^X-Ratelimit/{rl=rl" "substr($1,13)$2}
/^--- response body:/{printf "%s %s %s %s%s\n",ts,m,p,st,rl}
' data/wbstocks.log | tail -30

OUT
10:25:34.394 PUT /api/v3/stocks/743542 429 Limit:1 Reset:1 Retry:1
10:25:35.514 PUT /api/v3/stocks/743542 204 Remaining:0
10:25:35.641 PUT /api/v3/stocks/743542 429 Retry:1 Limit:1 Reset:1
10:25:36.752 PUT /api/v3/stocks/743542 204 Remaining:0
10:25:36.891 PUT /api/v3/stocks/743542 429 Limit:1 Retry:60 Reset:60
10:26:26.302 POST /api/v3/stocks/743542 429 Reset:11 Limit:1 Retry:11
10:26:26.405 POST /api/v3/stocks/743542 429 Retry:11 Limit:1 Reset:11
10:26:26.526 POST /api/v3/stocks/743542 429 Limit:1 Reset:11 Retry:11
10:26:37.009 PUT /api/v3/stocks/743542 204 Remaining:0
10:26:37.128 PUT /api/v3/stocks/743542 429 Retry:1 Limit:1 Reset:1
10:26:38.234 PUT /api/v3/stocks/743542 204 Remaining:0
10:26:38.356 PUT /api/v3/stocks/743542 429 Retry:1 Limit:1 Reset:1
10:26:39.466 PUT /api/v3/stocks/743542 204 Remaining:0
10:26:39.598 PUT /api/v3/stocks/743542 429 Limit:1 Reset:1 Retry:1
10:26:40.715 PUT /api/v3/stocks/743542 204 Remaining:0
10:26:40.835 PUT /api/v3/stocks/743542 429 Limit:1 Retry:60 Reset:60
10:27:26.299 POST /api/v3/stocks/743542 429 Reset:15 Limit:1 Retry:15
10:27:26.404 POST /api/v3/stocks/743542 429 Retry:15 Reset:15 Limit:1
10:27:26.510 POST /api/v3/stocks/743542 429 Reset:15 Retry:15 Limit:1
10:27:40.951 PUT /api/v3/stocks/743542 204 Remaining:0
10:27:41.075 PUT /api/v3/stocks/743542 429 Retry:1 Limit:1 Reset:1
10:27:42.187 PUT /api/v3/stocks/743542 204 Remaining:0
10:27:42.304 PUT /api/v3/stocks/743542 429 Limit:1 Reset:1 Retry:1
10:27:43.416 PUT /api/v3/stocks/743542 204 Remaining:0
10:27:43.533 PUT /api/v3/stocks/743542 429 Reset:1 Limit:1 Retry:1
10:27:44.639 PUT /api/v3/stocks/743542 204 Remaining:0
10:27:44.756 PUT /api/v3/stocks/743542 429 Limit:1 Reset:60 Retry:60
10:28:26.307 POST /api/v3/stocks/743542 429 Retry:19 Limit:1 Reset:19
10:28:26.412 POST /api/v3/stocks/743542 429 Reset:19 Retry:19 Limit:1
10:28:26.529 POST /api/v3/stocks/743542 429 Reset:19 Retry:19 Limit:1
bash
IN
{
  "command": "cd /Users/tim/MyProjects/wb-api && grep -n \"func (q \\*Queue) Reconcile\" -B12 -A75 internal/queue/queue.go"
}
OUT
Error: No such tool available: bash. Tool names are case-sensitive: call Bash instead.
Главная причина найдена: сервис шлёт следующий запрос сразу после успешного, получает 429, и после четырёх подряд WB банит на 60 секунд. Теперь проверю, как очередь ведёт себя, когда чтение остатков не удалось.
Bash
IN
grep -n "func (q \*Queue) Reconcile" -B12 -A80 internal/queue/queue.go

OUT
154-//     was empty/missing or just this one row disappeared).
155-//   - actual: barcode -> quantity WB reports it currently has, for every
156-//     barcode whose chrtId could be resolved and read. A barcode absent
157-//     from this map is treated as "actual unknown", which is conservatively
158-//     priority 1 rather than assumed to be in sync.
159-//   - resolvedChrtID: barcode -> chrtId, from the product catalog. A
160-//     barcode absent here cannot be sent to WB at all and is parked in
161-//     "attention" until it resolves.
162-//
163-// In-flight items are updated (desired/actual bookkeeping) but left out of
164-// the dispatch heap; Complete finalizes their priority using the quantity
165-// that was actually sent, which may by then be stale.
166:func (q *Queue) Reconcile(now time.Time, desired map[string]int64, actual map[string]int64, resolvedChrtID map[string]int64) {
167-	q.mu.Lock()
168-	defer q.mu.Unlock()
169-
170-	seen := make(map[string]struct{}, len(desired)+len(q.items))
171-	for b := range desired {
172-		seen[b] = struct{}{}
173-	}
174-	for b := range q.items {
175-		seen[b] = struct{}{}
176-	}
177-
178-	q.heap = q.heap[:0]
179-
180-	for b := range seen {
181-		dqty := desired[b] // zero value if absent: the zero-on-missing rule
182-
183-		it, known := q.items[b]
184-		if !known {
185-			it = &item{barcode: b, dirtySince: now, updatedAt: now}
186-			q.items[b] = it
187-		}
188-
189-		changed := known && it.desired != dqty
190-		firstSeen := !known
191-		it.desired = dqty
192-		it.updatedAt = now
193-		if firstSeen || changed {
194-			it.dirtySince = now
195-		}
196-
197-		chrtID, resolved := resolvedChrtID[b]
198-		if !resolved {
199-			it.chrtID = 0
200-			it.attention = attentionUnresolved
201-			it.attentionReason = "barcode not found in WB product catalog (chrtId unresolved)"
202-			continue // never dispatchable until it resolves
203-		}
204-		it.chrtID = chrtID
205-		if it.attention == attentionUnresolved {
206-			it.attention = attentionNone
207-			it.attentionReason = ""
208-		}
209-
210-		if it.inFlight {
211-			// Its fate is decided by the matching Complete call, using
212-			// whatever "desired" was current at completion time.
213-			continue
214-		}
215-
216-		if it.attention == attentionBusiness {
217-			if changed || firstSeen || dqty != it.attentionDesiredAt {
218-				it.attention = attentionNone
219-				it.attentionReason = ""
220-			} else {
221-				continue // same requirement that was already rejected; stay parked
222-			}
223-		}
224-
225-		if aqty, ok := actual[b]; ok {
226-			it.actual = aqty
227-			it.hasActual = true
228-		}
229-
230-		if !it.hasActual || it.actual != it.desired {
231-			it.priority = 1
232-			heap.Push(&q.heap, it)
233-		} else {
234-			it.priority = 2
235-		}
236-	}
237-
238-	q.cond.Broadcast()
239-}
240-
241-// Next blocks until a priority-1, resolved, not-already-claimed item is
242-// available, or ctx is done. On success it marks the item in-flight (so no
243-// other caller can receive it) and captures the quantity being sent.
244-func (q *Queue) Next(ctx context.Context) (Job, bool) {
245-	done := make(chan struct{})
246-	defer close(done)
Bash
IN
sed -n 40,100p internal/config/config.go; sed -n 150,215p internal/config/config.go; sed -n 1,60p internal/ratecontrol/aimd_test.go; grep -n "StartInFlight\|MinInFlight\|MaxInFlight" -r internal cmd .env.example | grep -v _test | head -20

OUT
	// warehouse if there is exactly one, failing loudly otherwise.
	WarehouseID int64

	StocksCSVPath string

	HTTPAddr string

	StateFilePath string

	LogFilePath       string
	LogMaxSizeMB      int
	LogRetentionFiles int

	SyncInterval           time.Duration
	CatalogRefreshInterval time.Duration
	HTTPRequestTimeout     time.Duration

	SyncMode SyncMode

	// StartInFlight/MinInFlight/MaxInFlightCeiling bound the adaptive
	// concurrency controller (see internal/ratecontrol).
	StartInFlight      int
	MinInFlight        int
	MaxInFlightCeiling int

	// StocksReadBatchSize caps how many chrtIds go into one "read actual
	// stocks" request (reading is not restricted by the "one item, one
	// request" rule — see plan section 1/2).
	StocksReadBatchSize int

	// ContentPageSize caps how many cards are requested per content-api
	// page (API hard limit is 100).
	ContentPageSize int
}

// Lookup returns the raw value for an environment variable and whether it
// was set at all, matching the shape of os.LookupEnv so production code can
// pass that function directly while tests pass an in-memory map.
type Lookup func(key string) (string, bool)

// Load builds a Config from the given Lookup, applying defaults for
// anything not set and validating required/well-formed values.
func Load(getenv Lookup) (Config, error) {
	cfg := Config{
		ContentAPIBase:         "https://content-api.essentq.ru",
		MarketplaceAPIBase:     "https://marketplace-api.essentq.ru",
		CommonAPIBase:          "https://common-api.essentq.ru",
		StocksCSVPath:          "./stocks.csv",
		HTTPAddr:               ":8080",
		StateFilePath:          "./data/state.json",
		LogFilePath:            "./data/wbstocks.log",
		LogMaxSizeMB:           50,
		LogRetentionFiles:      5,
		SyncInterval:           60 * time.Second,
		CatalogRefreshInterval: 10 * time.Minute,
		HTTPRequestTimeout:     15 * time.Second,
		SyncMode:               SyncModeSingle,
		StartInFlight:          2,
		MinInFlight:            1,
		MaxInFlightCeiling:     64,
		StocksReadBatchSize:    1000,
			errs = append(errs, fmt.Sprintf("WB_WAREHOUSE_ID: not an integer: %v", err))
		} else {
			cfg.WarehouseID = n
		}
	}

	cfg.ContentAPIBase = trimSlash(stringOr("WB_CONTENT_API_BASE", cfg.ContentAPIBase))
	cfg.MarketplaceAPIBase = trimSlash(stringOr("WB_MARKETPLACE_API_BASE", cfg.MarketplaceAPIBase))
	cfg.CommonAPIBase = trimSlash(stringOr("WB_COMMON_API_BASE", cfg.CommonAPIBase))

	cfg.StocksCSVPath = stringOr("STOCKS_CSV_PATH", cfg.StocksCSVPath)
	cfg.HTTPAddr = stringOr("HTTP_ADDR", cfg.HTTPAddr)
	cfg.StateFilePath = stringOr("STATE_FILE_PATH", cfg.StateFilePath)
	cfg.LogFilePath = stringOr("LOG_FILE_PATH", cfg.LogFilePath)

	cfg.LogMaxSizeMB = intOr("LOG_MAX_SIZE_MB", cfg.LogMaxSizeMB)
	cfg.LogRetentionFiles = intOr("LOG_RETENTION_FILES", cfg.LogRetentionFiles)

	cfg.SyncInterval = durationSecondsOr("SYNC_INTERVAL_SECONDS", cfg.SyncInterval)
	cfg.CatalogRefreshInterval = durationSecondsOr("CATALOG_REFRESH_INTERVAL_SECONDS", cfg.CatalogRefreshInterval)
	cfg.HTTPRequestTimeout = durationSecondsOr("HTTP_REQUEST_TIMEOUT_SECONDS", cfg.HTTPRequestTimeout)

	cfg.StartInFlight = intOr("START_IN_FLIGHT", cfg.StartInFlight)
	cfg.MinInFlight = intOr("MIN_IN_FLIGHT", cfg.MinInFlight)
	cfg.MaxInFlightCeiling = intOr("MAX_IN_FLIGHT_CEILING", cfg.MaxInFlightCeiling)
	cfg.StocksReadBatchSize = intOr("STOCKS_READ_BATCH_SIZE", cfg.StocksReadBatchSize)
	cfg.ContentPageSize = intOr("CONTENT_PAGE_SIZE", cfg.ContentPageSize)

	if v, ok := getenv("SYNC_MODE"); ok && strings.TrimSpace(v) != "" {
		switch SyncMode(strings.TrimSpace(v)) {
		case SyncModeSingle, SyncModeBatch:
			cfg.SyncMode = SyncMode(strings.TrimSpace(v))
		default:
			errs = append(errs, fmt.Sprintf("SYNC_MODE: must be %q or %q, got %q", SyncModeSingle, SyncModeBatch, v))
		}
	}

	if cfg.ContentPageSize > 100 {
		errs = append(errs, "CONTENT_PAGE_SIZE: WB content-api caps cards list pages at 100")
	}
	if cfg.ContentPageSize <= 0 {
		errs = append(errs, "CONTENT_PAGE_SIZE: must be positive")
	}
	if cfg.StocksReadBatchSize <= 0 {
		errs = append(errs, "STOCKS_READ_BATCH_SIZE: must be positive")
	}
	if cfg.MinInFlight <= 0 {
		errs = append(errs, "MIN_IN_FLIGHT: must be positive")
	}
	if cfg.MaxInFlightCeiling < cfg.MinInFlight {
		errs = append(errs, "MAX_IN_FLIGHT_CEILING: must be >= MIN_IN_FLIGHT")
	}
	if cfg.StartInFlight < cfg.MinInFlight || cfg.StartInFlight > cfg.MaxInFlightCeiling {
		errs = append(errs, "START_IN_FLIGHT: must be within [MIN_IN_FLIGHT, MAX_IN_FLIGHT_CEILING]")
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return cfg, nil
}
package ratecontrol

import (
	"sync"
	"testing"
	"time"
)

func TestNew_StartsAtGivenLimit(t *testing.T) {
	c := New(Config{Start: 2, Min: 1, Max: 64, GrowEvery: 5})
	if c.Limit() != 2 {
		t.Fatalf("Limit() = %d, want 2", c.Limit())
	}
}

func TestTryAcquire_RespectsLimit(t *testing.T) {
	c := New(Config{Start: 2, Min: 1, Max: 64, GrowEvery: 5})
	now := time.Now()
	if !c.TryAcquire(now) {
		t.Fatal("1st acquire should succeed")
	}
	if !c.TryAcquire(now) {
		t.Fatal("2nd acquire should succeed (limit is 2)")
	}
	if c.TryAcquire(now) {
		t.Fatal("3rd acquire should fail: limit is 2 and both slots are taken")
	}
	c.Release()
	if !c.TryAcquire(now) {
		t.Fatal("acquire should succeed again after a Release")
	}
}

func TestOnSuccess_GrowsLimitEveryNSuccesses_CappedAtMax(t *testing.T) {
	c := New(Config{Start: 2, Min: 1, Max: 3, GrowEvery: 2})
	now := time.Now()
	c.OnSuccess(now)
	if c.Limit() != 2 {
		t.Fatalf("Limit() = %d, want still 2 after 1 success (grows every 2)", c.Limit())
	}
	c.OnSuccess(now)
	if c.Limit() != 3 {
		t.Fatalf("Limit() = %d, want 3 after 2 successes", c.Limit())
	}
	// Keep succeeding: must never exceed Max.
	for i := 0; i < 20; i++ {
		c.OnSuccess(now)
	}
	if c.Limit() != 3 {
		t.Fatalf("Limit() = %d, must not exceed Max=3", c.Limit())
	}
}

func TestOnThrottled_HalvesLimit_FlooredAtMin(t *testing.T) {
	c := New(Config{Start: 8, Min: 2, Max: 64, GrowEvery: 1})
	now := time.Now()
	c.OnThrottled(now, 0)
	if c.Limit() != 4 {
		t.Fatalf("Limit() = %d, want 4 (halved from 8)", c.Limit())
	}
internal/config/config.go:59:	// StartInFlight/MinInFlight/MaxInFlightCeiling bound the adaptive
internal/config/config.go:61:	StartInFlight      int
internal/config/config.go:62:	MinInFlight        int
internal/config/config.go:63:	MaxInFlightCeiling int
internal/config/config.go:97:		StartInFlight:          2,
internal/config/config.go:98:		MinInFlight:            1,
internal/config/config.go:99:		MaxInFlightCeiling:     64,
internal/config/config.go:172:	cfg.StartInFlight = intOr("START_IN_FLIGHT", cfg.StartInFlight)
internal/config/config.go:173:	cfg.MinInFlight = intOr("MIN_IN_FLIGHT", cfg.MinInFlight)
internal/config/config.go:174:	cfg.MaxInFlightCeiling = intOr("MAX_IN_FLIGHT_CEILING", cfg.MaxInFlightCeiling)
internal/config/config.go:196:	if cfg.MinInFlight <= 0 {
internal/config/config.go:199:	if cfg.MaxInFlightCeiling < cfg.MinInFlight {
internal/config/config.go:202:	if cfg.StartInFlight < cfg.MinInFlight || cfg.StartInFlight > cfg.MaxInFlightCeiling {
internal/syncengine/engine.go:603:	workers := e.cfg.MaxInFlightCeiling
internal/syncengine/engine.go:657:	workers := e.cfg.MaxInFlightCeiling
cmd/wbstocks/main.go:82:		Start: cfg.StartInFlight,
cmd/wbstocks/main.go:83:		Min:   cfg.MinInFlight,
cmd/wbstocks/main.go:84:		Max:   cfg.MaxInFlightCeiling,
Bash Read internal/syncengine/testserver_test.go
IN
sed -n 1,200p internal/syncengine/testserver_test.go

OUT
package syncengine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
)

// fakeWB is a small, scriptable stand-in for the three WB API groups used
// in integration-style tests below. It is deliberately simple: a real
// backend's full behaviour is covered at the wbclient layer (httptest
// already proves request/response shapes there); here it only needs to be
// a believable enough peer for the engine's orchestration logic.
type fakeWB struct {
	mu sync.Mutex

	cards      []cardFixture
	warehouses []whFixture

	// actual stock per chrtId, mutated by PUT so GET reflects sent values
	// unless overridden by stubs below.
	actual map[int64]int64

	// putStatus, if set, forces the HTTP status for every PUT regardless
	// of item content (used to simulate 409/429/5xx/4xx scenarios).
	putStatus int
	// putStatusFor forces a status for one specific chrtId (checked before putStatus).
	putStatusFor map[int64]int
	// putRetryAfterSeconds is sent as X-Ratelimit-Retry on throttled PUTs.
	putRetryAfterSeconds int

	putCount    int
	getCount    int
	cardsCalls  int
	pingCalls   map[string]int
	lastPutBody map[string]any

	applyPuts bool // if true, a successful PUT updates `actual` (so a later verification read reflects it)
}

type cardFixture struct {
	nmID   int64
	chrtID int64
	skus   []string
}

type whFixture struct {
	id   int64
	name string
}

func newFakeWB() *fakeWB {
	return &fakeWB{
		actual:       map[int64]int64{},
		putStatusFor: map[int64]int{},
		pingCalls:    map[string]int{},
		applyPuts:    true,
	}
}

func (f *fakeWB) server() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.pingCalls[r.Host]++
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/v3/warehouses", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []map[string]any
		for _, wh := range f.warehouses {
			out = append(out, map[string]any{"id": wh.id, "name": wh.name})
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/content/v2/get/cards/list", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.cardsCalls++
		cards := f.cards
		f.mu.Unlock()

		var cardsOut []map[string]any
		for _, c := range cards {
			cardsOut = append(cardsOut, map[string]any{
				"nmID": c.nmID,
				"sizes": []map[string]any{
					{"chrtID": c.chrtID, "skus": c.skus},
				},
			})
		}
		json.NewEncoder(w).Encode(map[string]any{
			"cards":  cardsOut,
			"cursor": map[string]any{"total": len(cards), "updatedAt": "t", "nmID": 0},
		})
	})
	mux.HandleFunc("/api/v3/stocks/", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)

		if r.Method == http.MethodPost {
			f.mu.Lock()
			f.getCount++
			ids, _ := body["chrtIds"].([]any)
			var stocks []map[string]any
			for _, idAny := range ids {
				id := int64(idAny.(float64))
				stocks = append(stocks, map[string]any{"chrtId": id, "amount": f.actual[id]})
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"stocks": stocks})
			return
		}

		// PUT
		f.mu.Lock()
		f.putCount++
		f.lastPutBody = body
		stocks, _ := body["stocks"].([]any)
		status := f.putStatus
		if status == 0 {
			status = 200
		}
		// Per-item override wins; if ANY item in the batch has an
		// override, apply the most specific one found.
		for _, s := range stocks {
			m := s.(map[string]any)
			id := int64(m["chrtId"].(float64))
			if st, ok := f.putStatusFor[id]; ok {
				status = st
			}
		}
		if status >= 200 && status < 300 && f.applyPuts {
			for _, s := range stocks {
				m := s.(map[string]any)
				id := int64(m["chrtId"].(float64))
				amt := int64(m["amount"].(float64))
				f.actual[id] = amt
			}
		}
		if status == 409 || status == 429 {
			w.Header().Set("X-Ratelimit-Retry", fmt.Sprintf("%d", f.putRetryAfterSeconds))
		}
		f.mu.Unlock()
		w.WriteHeader(status)
	})
	return httptest.NewServer(mux)
}

func (f *fakeWB) setActual(chrtID, qty int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actual[chrtID] = qty
}

func (f *fakeWB) counts() (puts, gets, cardsCalls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.putCount, f.getCount, f.cardsCalls
}
Bash
IN
cat >> internal/ratecontrol/aimd_test.go <<'EOF'

// --- pacing (minimum spacing between request starts) ---

func paced() *Controller {
	return New(Config{
		Start: 4, Min: 1, Max: 8, GrowEvery: 1000,
		StartInterval: time.Second, MinInterval: 200 * time.Millisecond, MaxInterval: 10 * time.Second,
		ProbeEvery: 3, BanThreshold: 10 * time.Second,
	})
}

func TestPacing_SpacesRequestStarts(t *testing.T) {
	c := paced()
	t0 := time.Now()
	if !c.TryAcquire(t0) {
		t.Fatal("first acquire should succeed")
	}
	c.Release()
	if c.TryAcquire(t0.Add(500 * time.Millisecond)) {
		t.Fatal("second acquire 500ms later must wait: spacing is 1s")
	}
	if !c.TryAcquire(t0.Add(time.Second)) {
		t.Fatal("acquire after the spacing elapsed should succeed")
	}
}

func TestPacing_DisabledWhenIntervalsZero(t *testing.T) {
	c := New(Config{Start: 4, Min: 1, Max: 8})
	t0 := time.Now()
	for i := 0; i < 4; i++ {
		if !c.TryAcquire(t0) {
			t.Fatalf("acquire %d should succeed with pacing disabled", i)
		}
	}
	if c.Interval() != 0 {
		t.Errorf("Interval() = %v, want 0", c.Interval())
	}
}

func TestPacing_ShortThrottleWidensIntervalAboveServerHint(t *testing.T) {
	c := New(Config{
		Start: 2, Min: 1, Max: 8,
		StartInterval: 200 * time.Millisecond, MinInterval: 100 * time.Millisecond, MaxInterval: 10 * time.Second,
		BanThreshold: 10 * time.Second,
	})
	c.OnThrottled(time.Now(), time.Second) // "retry in 1s"
	if got := c.Interval(); got < time.Second {
		t.Fatalf("Interval() = %v, want >= the server's 1s hint", got)
	}
}

func TestPacing_BanLengthRetryDoesNotWidenInterval(t *testing.T) {
	c := paced()
	before := c.Interval()
	now := time.Now()
	c.OnThrottled(now, 60*time.Second)
	if c.Interval() != before {
		t.Errorf("Interval() = %v, want unchanged %v: a 60s ban is a pause, not a pace signal", c.Interval(), before)
	}
	if !c.CooldownUntil().After(now.Add(59 * time.Second)) {
		t.Errorf("CooldownUntil = %v, want ~60s ahead", c.CooldownUntil())
	}
}

func TestPacing_IntervalWidenedIsCappedAtMax(t *testing.T) {
	c := New(Config{
		Start: 2, Min: 1, Max: 8,
		StartInterval: time.Second, MinInterval: 100 * time.Millisecond, MaxInterval: 3 * time.Second,
		BanThreshold: 30 * time.Second,
	})
	for i := 0; i < 20; i++ {
		c.OnThrottled(time.Now(), 5*time.Second)
	}
	if c.Interval() != 3*time.Second {
		t.Errorf("Interval() = %v, want capped at 3s", c.Interval())
	}
}

func TestPacing_ProbesDownAfterCleanStreak_FlooredAtMin(t *testing.T) {
	c := paced() // ProbeEvery 3, start 1s, min 200ms
	now := time.Now()
	for i := 0; i < 3; i++ {
		c.OnSuccess(now)
	}
	if got := c.Interval(); got >= time.Second {
		t.Fatalf("Interval() = %v, want shorter than 1s after a clean streak", got)
	}
	for i := 0; i < 600; i++ {
		c.OnSuccess(now)
	}
	if got := c.Interval(); got != 200*time.Millisecond {
		t.Errorf("Interval() = %v, want floored at 200ms", got)
	}
}

func TestPacing_ThrottleResetsProbeStreak(t *testing.T) {
	c := paced()
	now := time.Now()
	c.OnSuccess(now)
	c.OnSuccess(now)
	c.OnThrottled(now, time.Second) // streak broken
	w := c.Interval()
	c.OnSuccess(now) // 1st of a fresh streak: must not shrink yet
	if c.Interval() != w {
		t.Errorf("Interval() shrank to %v right after a throttle; streak should have reset", c.Interval())
	}
}
EOF
python3 - <<'EOF'
p='internal/syncengine/testserver_test.go'
s=open(p).read()
s=s.replace("""	applyPuts bool //""","""	// getFailFirst makes the first N stock-read POSTs answer 429 (with an
	// X-Ratelimit-Retry of getRetryAfterSeconds).
	getFailFirst         int
	getRetryAfterSeconds int

	// minPutGap, if > 0, makes the server answer 429 to any PUT that
	// arrives sooner than this after the previous accepted PUT — a stand-in
	// for WB's ~1 request/second marketplace limit.
	minPutGap     time.Duration
	lastPutAt     time.Time
	throttledPuts int

	applyPuts bool //""",1)
s=s.replace('\t"sync"\n)','\t"sync"\n\t"time"\n)',1)
s=s.replace("""			f.getCount++
""","""			f.getCount++
			if f.getFailFirst > 0 {
				f.getFailFirst--
				w.Header().Set("X-Ratelimit-Retry", fmt.Sprintf("%d", f.getRetryAfterSeconds))
				f.mu.Unlock()
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
""",1)
s=s.replace("""		// PUT
		f.mu.Lock()
		f.putCount++
""","""		// PUT
		f.mu.Lock()
		if f.minPutGap > 0 {
			if time.Since(f.lastPutAt) < f.minPutGap {
				f.throttledPuts++
				w.Header().Set("X-Ratelimit-Retry", "0")
				f.mu.Unlock()
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			f.lastPutAt = time.Now()
		}
		f.putCount++
""",1)
open(p,'w').write(s)
EOF
cat >> internal/syncengine/engine_test.go <<'EOF'

// A throttled stock read must be retried after the cooldown rather than
// skipped: skipping leaves the queue blind (actual unknown => everything
// priority 1) and the next tick fires another read straight into the ban.
func TestTick_ThrottledStockRead_IsRetriedAfterCooldown(t *testing.T) {
	fw := newFakeWB()
	fw.cards = []cardFixture{{nmID: 1, chrtID: 100, skus: []string{"111"}}}
	fw.setActual(100, 10) // already matches the CSV
	fw.getFailFirst = 2
	e, _ := buildEngine(t, fw, "баркод;остаток\n111;10\n")
	e.rate = ratecontrol.New(ratecontrol.Config{Start: 2, Min: 1, Max: 8, DefaultCooldown: 20 * time.Millisecond})
	ctx := context.Background()
	if err := e.ResolveWarehouseID(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.cat.Refresh(ctx, e.client, e.cfg.ContentPageSize); err != nil {
		t.Fatal(err)
	}
	if err := e.tick(ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	snap := e.q.Snapshot()
	if len(snap) != 1 || snap[0].Priority != 2 {
		t.Fatalf("after retried read item should be in sync (priority 2), got %+v", snap)
	}
	if _, gets, _ := fw.counts(); gets != 3 {
		t.Errorf("read attempts = %d, want 3 (2 throttled + 1 success)", gets)
	}
}

// End to end: against a server that only accepts one PUT per gap, the
// paced engine must sync everything with only a handful of 429s.
func TestRun_PacedAgainstStrictServer_SyncsAllWithFewThrottles(t *testing.T) {
	fw := newFakeWB()
	fw.minPutGap = 40 * time.Millisecond
	csv := "баркод;остаток\n"
	for i := 1; i <= 12; i++ {
		fw.cards = append(fw.cards, cardFixture{nmID: int64(i), chrtID: int64(100 + i), skus: []string{fmt.Sprintf("b%d", i)}})
		csv += fmt.Sprintf("b%d;5\n", i)
	}
	e, _ := buildEngine(t, fw, csv)
	e.cfg.SyncInterval = time.Hour
	e.rate = ratecontrol.New(ratecontrol.Config{
		Start: 4, Min: 1, Max: 8, GrowEvery: 1000, DefaultCooldown: 20 * time.Millisecond,
		StartInterval: 50 * time.Millisecond, MinInterval: 45 * time.Millisecond, MaxInterval: time.Second,
		ProbeEvery: 1000, BanThreshold: 10 * time.Second,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	deadline := time.Now().Add(5 * time.Second)
	for e.Status().Counts.Priority2 < 12 {
		if time.Now().After(deadline) {
			t.Fatalf("not all synced: %+v", e.Status().Counts)
		}
		time.Sleep(10 * time.Millisecond)
	}
	fw.mu.Lock()
	throttled := fw.throttledPuts
	fw.mu.Unlock()
	if throttled > 2 {
		t.Errorf("throttled PUTs = %d, want <= 2 with pacing", throttled)
	}
}
EOF
grep -q '"fmt"' internal/syncengine/engine_test.go || sed -i '' 's#^import (#import (\n\t"fmt"#' internal/syncengine/engine_test.go
gofmt -w internal; go vet ./internal/ratecontrol ./internal/syncengine 2>&1 | head

OUT
# wbstocks/internal/ratecontrol
# [wbstocks/internal/ratecontrol]
vet: internal/ratecontrol/aimd_test.go:156:3: unknown field StartInterval in struct literal of type Config
# wbstocks/internal/syncengine
# [wbstocks/internal/syncengine]
vet: internal/syncengine/engine_test.go:467:3: unknown field StartInterval in struct literal of type ratecontrol.Config
[This command modified 1 file you've previously read: internal/syncengine/testserver_test.go. Call Read before editing.]
Тесты написаны и не компилируются — как и должно быть. Теперь реализация: темп запросов в ratecontrol.

Bash
IN
python3 - <<'EOF'
p='internal/ratecontrol/aimd.go'
s=open(p).read()

s=s.replace("""	DefaultCooldown time.Duration
}""","""	DefaultCooldown time.Duration

	// Pacing: a minimum spacing between the *starts* of consecutive
	// requests. WB's marketplace limit is a request-rate limit (observed:
	// ~1 request/second on the training stand), which a concurrency cap
	// alone cannot respect — sending the next request the instant the
	// previous one returns gets a 429 every time, and a few 429s in a row
	// earn a 60s ban. The spacing is learned: widened when WB throttles,
	// probed back down after a clean streak. MaxInterval == 0 disables
	// pacing entirely.
	StartInterval time.Duration
	MinInterval   time.Duration
	MaxInterval   time.Duration
	// ProbeEvery is how many consecutive successes shrink the spacing by
	// 10% (default 30).
	ProbeEvery int
	// BanThreshold: a throttle whose Retry hint is at least this long is
	// a ban/penalty window, not a pace signal — it pauses everything but
	// does not teach the spacing (default 10s).
	BanThreshold time.Duration
}""",1)

s=s.replace("""	successStreak int
	cooldownUntil time.Time
""","""	successStreak int
	cooldownUntil time.Time

	interval, minInterval, maxInterval time.Duration
	probeEvery                         int
	banThreshold                       time.Duration
	probeStreak                        int
	nextAllowed                        time.Time
""",1)

s=s.replace("""	start := cfg.Start
	if start < cfg.Min {""","""	if cfg.ProbeEvery <= 0 {
		cfg.ProbeEvery = 30
	}
	if cfg.BanThreshold <= 0 {
		cfg.BanThreshold = 10 * time.Second
	}
	interval := cfg.StartInterval
	if interval < cfg.MinInterval {
		interval = cfg.MinInterval
	}
	if cfg.MaxInterval > 0 && interval > cfg.MaxInterval {
		interval = cfg.MaxInterval
	}
	if cfg.MaxInterval <= 0 {
		interval = 0 // pacing disabled
	}
	start := cfg.Start
	if start < cfg.Min {""",1)

s=s.replace("""		limit:     start,
	}""","""		limit:     start,

		interval:     interval,
		minInterval:  cfg.MinInterval,
		maxInterval:  cfg.MaxInterval,
		probeEvery:   cfg.ProbeEvery,
		banThreshold: cfg.BanThreshold,
	}""",1)

s=s.replace("""	if c.current >= c.limit {
		return false
	}
	c.current++
	return true""","""	if now.Before(c.nextAllowed) {
		return false
	}
	if c.current >= c.limit {
		return false
	}
	c.current++
	if c.interval > 0 {
		c.nextAllowed = now.Add(c.interval)
	}
	return true""",1)

s=s.replace("""	c.successStreak++
	if c.successStreak >= c.growEvery {""","""	c.probeStreak++
	if c.interval > c.minInterval && c.probeStreak >= c.probeEvery {
		c.probeStreak = 0
		c.interval = c.interval * 9 / 10
		if c.interval < c.minInterval {
			c.interval = c.minInterval
		}
	}

	c.successStreak++
	if c.successStreak >= c.growEvery {""",1)

s=s.replace("""	c.successStreak = 0
	c.limit = c.limit / 2""","""	c.successStreak = 0
	c.probeStreak = 0
	if c.maxInterval > 0 && retryAfter < c.banThreshold {
		// Teach the spacing: at least the server's own hint (plus a small
		// margin for jitter) and at least 25% wider than what just failed.
		widened := c.interval * 5 / 4
		if hint := retryAfter + 100*time.Millisecond; hint > widened && retryAfter > 0 {
			widened = hint
		}
		if widened > c.maxInterval {
			widened = c.maxInterval
		}
		c.interval = widened
	}
	c.limit = c.limit / 2""",1)

s=s.replace("""// CooldownUntil returns""","""// Interval returns the current minimum spacing between request starts
// (0 when pacing is disabled).
func (c *Controller) Interval() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.interval
}

// CooldownUntil returns""",1)
open(p,'w').write(s)
EOF
gofmt -w internal; go test ./internal/ratecontrol 2>&1 | tail -15

OUT
ok  	wbstocks/internal/ratecontrol	0.474s
Bash
IN
grep -n "durationSecondsOr" -B2 -A18 internal/config/config.go | sed -n 1,60p; grep -n "START_IN_FLIGHT" -B2 -A4 .env.example; sed -n 95,125p internal/config/config_test.go

OUT
130-		return n
131-	}
132:	durationSecondsOr := func(key string, cur time.Duration) time.Duration {
133-		v, ok := getenv(key)
134-		if !ok || strings.TrimSpace(v) == "" {
135-			return cur
136-		}
137-		n, err := strconv.Atoi(strings.TrimSpace(v))
138-		if err != nil {
139-			errs = append(errs, fmt.Sprintf("%s: not an integer number of seconds: %v", key, err))
140-			return cur
141-		}
142-		return time.Duration(n) * time.Second
143-	}
144-
145-	cfg.WBToken = requireString("WB_TOKEN")
146-
147-	if v, ok := getenv("WB_WAREHOUSE_ID"); ok && strings.TrimSpace(v) != "" {
148-		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
149-		if err != nil {
150-			errs = append(errs, fmt.Sprintf("WB_WAREHOUSE_ID: not an integer: %v", err))
--
166-	cfg.LogRetentionFiles = intOr("LOG_RETENTION_FILES", cfg.LogRetentionFiles)
167-
168:	cfg.SyncInterval = durationSecondsOr("SYNC_INTERVAL_SECONDS", cfg.SyncInterval)
169:	cfg.CatalogRefreshInterval = durationSecondsOr("CATALOG_REFRESH_INTERVAL_SECONDS", cfg.CatalogRefreshInterval)
170:	cfg.HTTPRequestTimeout = durationSecondsOr("HTTP_REQUEST_TIMEOUT_SECONDS", cfg.HTTPRequestTimeout)
171-
172-	cfg.StartInFlight = intOr("START_IN_FLIGHT", cfg.StartInFlight)
173-	cfg.MinInFlight = intOr("MIN_IN_FLIGHT", cfg.MinInFlight)
174-	cfg.MaxInFlightCeiling = intOr("MAX_IN_FLIGHT_CEILING", cfg.MaxInFlightCeiling)
175-	cfg.StocksReadBatchSize = intOr("STOCKS_READ_BATCH_SIZE", cfg.StocksReadBatchSize)
176-	cfg.ContentPageSize = intOr("CONTENT_PAGE_SIZE", cfg.ContentPageSize)
177-
178-	if v, ok := getenv("SYNC_MODE"); ok && strings.TrimSpace(v) != "" {
179-		switch SyncMode(strings.TrimSpace(v)) {
180-		case SyncModeSingle, SyncModeBatch:
181-			cfg.SyncMode = SyncMode(strings.TrimSpace(v))
182-		default:
183-			errs = append(errs, fmt.Sprintf("SYNC_MODE: must be %q or %q, got %q", SyncModeSingle, SyncModeBatch, v))
184-		}
185-	}
186-
187-	if cfg.ContentPageSize > 100 {
188-		errs = append(errs, "CONTENT_PAGE_SIZE: WB content-api caps cards list pages at 100")
40-
41-# Начальная/минимальная/максимальная адаптивная параллельность запросов.
42:START_IN_FLIGHT=2
43-MIN_IN_FLIGHT=1
44-MAX_IN_FLIGHT_CEILING=64
45-
46-# Сколько chrtId запрашивать за один вызов чтения фактических остатков,
func TestLoad_OverridesApplied(t *testing.T) {
	env := minimalEnv()
	env["WB_CONTENT_API_BASE"] = "https://content-api.example.test"
	env["STOCKS_CSV_PATH"] = "/tmp/custom.csv"
	env["SYNC_INTERVAL_SECONDS"] = "5"
	env["SYNC_MODE"] = "batch"
	env["HTTP_ADDR"] = ":9999"

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ContentAPIBase != "https://content-api.example.test" {
		t.Errorf("ContentAPIBase = %q, want override", cfg.ContentAPIBase)
	}
	if cfg.StocksCSVPath != "/tmp/custom.csv" {
		t.Errorf("StocksCSVPath = %q, want override", cfg.StocksCSVPath)
	}
	if cfg.SyncInterval != 5*time.Second {
		t.Errorf("SyncInterval = %v, want 5s", cfg.SyncInterval)
	}
	if cfg.SyncMode != SyncModeBatch {
		t.Errorf("SyncMode = %q, want batch", cfg.SyncMode)
	}
	if cfg.HTTPAddr != ":9999" {
		t.Errorf("HTTPAddr = %q, want :9999", cfg.HTTPAddr)
	}
}

func TestLoad_InvalidSyncMode_Errors(t *testing.T) {
	env := minimalEnv()
Добавляю настройки (тест → код), затем переписываю чтение остатков в движке.

Bash
IN
cat >> internal/config/config_test.go <<'EOF'

func TestLoad_RatePacingDefaultsAndOverrides(t *testing.T) {
	cfg, err := Load(lookup(minimalEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RateStartInterval != 1200*time.Millisecond || cfg.RateMinInterval != 200*time.Millisecond || cfg.RateMaxInterval != 10*time.Second {
		t.Errorf("defaults = %v/%v/%v", cfg.RateStartInterval, cfg.RateMinInterval, cfg.RateMaxInterval)
	}

	env := minimalEnv()
	env["RATE_START_INTERVAL_MS"] = "500"
	env["RATE_MIN_INTERVAL_MS"] = "100"
	env["RATE_MAX_INTERVAL_MS"] = "4000"
	cfg, err = Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RateStartInterval != 500*time.Millisecond || cfg.RateMinInterval != 100*time.Millisecond || cfg.RateMaxInterval != 4*time.Second {
		t.Errorf("overrides = %v/%v/%v", cfg.RateStartInterval, cfg.RateMinInterval, cfg.RateMaxInterval)
	}
}

func TestLoad_RatePacingInconsistentBounds_Errors(t *testing.T) {
	env := minimalEnv()
	env["RATE_MIN_INTERVAL_MS"] = "3000"
	env["RATE_MAX_INTERVAL_MS"] = "1000"
	if _, err := Load(lookup(env)); err == nil {
		t.Fatal("want error when RATE_MIN_INTERVAL_MS > RATE_MAX_INTERVAL_MS")
	}
}
EOF
python3 - <<'EOF'
p='internal/config/config.go'
s=open(p).read()
s=s.replace("""	// StocksReadBatchSize caps""","""	// RateStartInterval/RateMinInterval/RateMaxInterval bound the learned
	// minimum spacing between request starts (see internal/ratecontrol):
	// WB limits request *rate*, not just concurrency.
	RateStartInterval time.Duration
	RateMinInterval   time.Duration
	RateMaxInterval   time.Duration

	// StocksReadBatchSize caps""",1)
s=s.replace("""		StocksReadBatchSize:    1000,""","""		RateStartInterval:      1200 * time.Millisecond,
		RateMinInterval:        200 * time.Millisecond,
		RateMaxInterval:        10 * time.Second,
		StocksReadBatchSize:    1000,""",1)
s=s.replace("""	cfg.WBToken = requireString""","""	durationMillisOr := func(key string, cur time.Duration) time.Duration {
		v, ok := getenv(key)
		if !ok || strings.TrimSpace(v) == "" {
			return cur
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Sprintf("%s: must be a positive integer number of milliseconds", key))
			return cur
		}
		return time.Duration(n) * time.Millisecond
	}

	cfg.WBToken = requireString""",1)
s=s.replace("""	cfg.StocksReadBatchSize = intOr(""","""	cfg.RateStartInterval = durationMillisOr("RATE_START_INTERVAL_MS", cfg.RateStartInterval)
	cfg.RateMinInterval = durationMillisOr("RATE_MIN_INTERVAL_MS", cfg.RateMinInterval)
	cfg.RateMaxInterval = durationMillisOr("RATE_MAX_INTERVAL_MS", cfg.RateMaxInterval)
	cfg.StocksReadBatchSize = intOr(""",1)
s=s.replace("""	if cfg.MinInFlight <= 0 {""","""	if cfg.RateMinInterval > cfg.RateMaxInterval {
		errs = append(errs, "RATE_MIN_INTERVAL_MS: must be <= RATE_MAX_INTERVAL_MS")
	}
	if cfg.MinInFlight <= 0 {""",1)
open(p,'w').write(s)

p='.env.example'
s=open(p).read()
s=s.replace("""# Сколько chrtId запрашивать""","""# Адаптивный темп: минимальный интервал между стартами запросов (мс).
# WB ограничивает частоту запросов (на учебном стенде ~1 запрос/сек), а не
# только параллельность. Сервис стартует с START, расширяет интервал при 429
# и осторожно уменьшает его (не ниже MIN) при серии успехов.
RATE_START_INTERVAL_MS=1200
RATE_MIN_INTERVAL_MS=200
RATE_MAX_INTERVAL_MS=10000

# Сколько chrtId запрашивать""",1)
open(p,'w').write(s)

p='cmd/wbstocks/main.go'
s=open(p).read()
s=s.replace("""		Max:   cfg.MaxInFlightCeiling,
""","""		Max:   cfg.MaxInFlightCeiling,

		StartInterval: cfg.RateStartInterval,
		MinInterval:   cfg.RateMinInterval,
		MaxInterval:   cfg.RateMaxInterval,
""",1)
open(p,'w').write(s)

# engine
p='internal/syncengine/engine.go'
s=open(p).read()
old=s[s.index("		chunk := chrtIDs[i:end]\n"):s.index("		for chrtID, qty := range amounts {")]
new='''		chunk := chrtIDs[i:end]
		amounts, res, ok := e.readStocksGated(ctx, chunk)
		if !ok {
			if res.Class == wbclient.ClassFatal {
				reason := fmt.Sprintf("read actual stocks: HTTP %d: %s", res.HTTPStatus, res.Message)
				e.setHalted(reason)
				return errors.New(reason)
			}
			continue
		}
'''
s=s.replace(old,new,1)
s=s.replace("""func (e *Engine) setNextTickAt""","""// maxReadAttempts bounds how many times one stock-read chunk is retried
// within a tick when WB throttles it.
const maxReadAttempts = 4

// readStocksGated reads actual stock for one chunk of chrtIds through the
// same rate gate the writes use. Reads draw on the same marketplace budget
// as PUTs; firing them ungated straight into a 429 ban both fails the read
// and prolongs the ban for everything else. A throttled read waits out the
// cooldown and is retried a few times. ok is false if no usable answer was
// obtained (res then describes the last response, e.g. a fatal 401).
func (e *Engine) readStocksGated(ctx context.Context, chunk []int64) (map[int64]int64, wbclient.Response, bool) {
	var last wbclient.Response
	for attempt := 1; attempt <= maxReadAttempts; attempt++ {
		if !e.waitForSlot(ctx) {
			return nil, last, false
		}
		amounts, res, err := e.client.GetStocks(ctx, e.WarehouseID(), chunk)
		e.rate.Release()
		now := time.Now()
		if err != nil {
			e.logger.Errorf("read actual stocks: %v", err)
			return nil, res, false
		}
		last = res
		switch res.Class {
		case wbclient.ClassSuccess:
			e.rate.OnSuccess(now)
			return amounts, res, true
		case wbclient.ClassRetry:
			if res.HTTPStatus == 409 || res.HTTPStatus == 429 {
				e.rate.OnThrottled(now, res.RetryAfter)
			}
			e.logger.Errorf("read actual stocks: HTTP %d (attempt %d/%d): %s", res.HTTPStatus, attempt, maxReadAttempts, res.Message)
		default:
			e.logger.Errorf("read actual stocks: HTTP %d: %s", res.HTTPStatus, res.Message)
			return nil, res, false
		}
	}
	return nil, last, false
}

func (e *Engine) setNextTickAt""",1)

# status fields
s=s.replace("""	SyncInterval       time.Duration
	Counts ""","""	SyncInterval       time.Duration
	PaceInterval       time.Duration // learned minimum spacing between WB requests (0 = pacing off)
	CooldownUntil      time.Time     // WB asked us to pause until then (zero = no pause)
	Counts """,1)
s=s.replace("""		SyncInterval:     e.cfg.SyncInterval,
""","""		SyncInterval:     e.cfg.SyncInterval,
		PaceInterval:     e.rate.Interval(),
		CooldownUntil:    e.rate.CooldownUntil(),
""",1)
open(p,'w').write(s)
EOF
gofmt -w .; go vet ./... && go test ./... -race 2>&1 | tail -20

OUT
?   	wbstocks/cmd/wbstocks	[no test files]
ok  	wbstocks/internal/applog	(cached)
ok  	wbstocks/internal/catalog	(cached)
ok  	wbstocks/internal/config	1.257s
ok  	wbstocks/internal/csvsource	(cached)
ok  	wbstocks/internal/envfile	(cached)
ok  	wbstocks/internal/queue	(cached)
ok  	wbstocks/internal/ratecontrol	1.265s
ok  	wbstocks/internal/state	(cached)
ok  	wbstocks/internal/syncengine	4.423s
ok  	wbstocks/internal/wbclient	(cached)
ok  	wbstocks/internal/webui	1.373s
Bash
IN
python3 - <<'EOF'
p='internal/webui/webui_test.go'
s=open(p).read()
s=s.replace('''"nextTickMs", "tickInProgress", "lastTickMs"}''','''"nextTickMs", "tickInProgress", "lastTickMs", "paceMs", "cooldownUntilMs"}''',1)
open(p,'w').write(s)
p='internal/webui/webui.go'
s=open(p).read()
s=s.replace('''		"perMinute":      st.AchievedPerMinute,
''','''		"perMinute":      st.AchievedPerMinute,
		"paceMs":         st.PaceInterval.Milliseconds(),
		"cooldownUntilMs": ms(st.CooldownUntil),
''',1)
s=s.replace('''  <div>В полёте<br><span class="big" id="inflight">—</span></div>
</div>''','''  <div>В полёте<br><span class="big" id="inflight">—</span></div>
  <div>Темп отправки<br><span class="big" id="pace">—</span>
    <div class="lg" id="pausestate">&nbsp;</div></div>
</div>''',1)
s=s.replace('''  function poll(){''','''  function renderPace(){
    if(!last)return;
    var perMin=last.paceMs>0?Math.floor(60000/last.paceMs):null;
    $('pace').textContent=perMin===null?'без ограничения':'≤ '+perMin+' / мин';
    var left=last.cooldownUntilMs-now();
    $('pausestate').textContent=left>0?'пауза от WB: ещё '+fmtDur(left):'интервал '+(last.paceMs||0)+' мс, факт '+Math.round(last.perMinute)+' / мин';
  }
  function poll(){''',1)
s=s.replace("setInterval(render,250);","setInterval(function(){render();renderPace()},250);",1)
open(p,'w').write(s)

p='internal/syncengine/engine.go'
s=open(p).read()
n=s.count("	workers := e.cfg.MaxInFlightCeiling\n")
s=s.replace("	workers := e.cfg.MaxInFlightCeiling\n","	workers := workerCount(e.cfg.MaxInFlightCeiling)\n")
s=s.replace("// --- run modes ---","""// maxWorkers caps the dispatcher goroutines. Each worker claims a job from
// the queue before waiting for a rate slot, so a large pool would show
// dozens of items as "in flight" that are really just waiting their turn;
// with request pacing, more than a handful of workers buys nothing.
const maxWorkers = 8

func workerCount(ceiling int) int {
	if ceiling > maxWorkers {
		ceiling = maxWorkers
	}
	if ceiling < 1 {
		ceiling = 1
	}
	return ceiling
}

// --- run modes ---""",1)
open(p,'w').write(s)
print(n)
EOF
gofmt -w .; go vet ./... && go test ./... -race 2>&1 | grep -v "^ok\|no test files"; sed -n 625,640p internal/syncengine/engine.go | head -5

OUT
2
// maxWorkers caps the dispatcher goroutines. Each worker claims a job from
// the queue before waiting for a rate slot, so a large pool would show
// dozens of items as "in flight" that are really just waiting their turn;
// with request pacing, more than a handful of workers buys nothing.
const maxWorkers = 8
Bash
IN
tail -12 DECISIONS.md | cut -c1-120; cat >> DECISIONS.md <<'EOF'

## Темп запросов: интервал между стартами, а не только параллельность

**Наблюдение (лог учебного стенда).** WB отвечал `204`, и сервис через ~120 мс
слал следующий PUT → `429` с `X-Ratelimit-Retry: 1`; после четырёх таких
подряд — `429 … banned for repeated 429`, `Retry: 60`. Итог: ~4 успешных
запроса в минуту вместо ~55. Параллельность тут ни при чём: лимит стенда —
частота (≈1 запрос/сек), а AIMD по числу запросов «в полёте» её не видит.

**Решение.** `ratecontrol` держит минимальный интервал между *стартами*
запросов и сам его подбирает: 429 с короткой подсказкой расширяет интервал
(не меньше подсказки сервера + запас, не меньше +25%); серия успехов
(`ProbeEvery`) осторожно сжимает на 10% до `RATE_MIN_INTERVAL_MS`. 429 с
подсказкой ≥ 10 с — это бан: пауза на всех, но интервал не «учится».

**Чтение остатков идёт через тот же шлюз.** Раньше оно било в API мимо
ограничителя, во время бана получало 429, молча пропускалось и продлевало
бан. Теперь оно ждёт паузу и повторяется (до 4 раз за проход).

**Воркеров не больше 8** (`maxWorkers`): воркер забирает задачу из очереди
до ожидания слота, и большой пул показывал десятки товаров «в полёте», хотя
они просто ждали очереди на слот.
EOF

OUT
## 7. Проверка живого WB-тестового контура

Из песочницы (и из облачного контейнера, и из устройства пользователя)
сетевой доступ к `essentq.ru` закрыт allowlist’ом исходящих соединений
аккаунта — это подтверждено прямым `curl`-пробой с обеих сторон. Поэтому
реальный вызов «Проверка»/ping к настоящему тестовому контуру WB не мог
быть выполнен агентом; вся работа с реальным API проверена через
локальный fake-сервер (`httptest`), полностью повторяющий документированные
форматы запросов/ответов WB. Первый реальный прогон против `essentq.ru`
выполняется пользователем самостоятельно при сдаче («Проверка» + один
проход), как и требует задание.
Починил: сервис теперь держит интервал между запросами и сам подбирает его под ограничения WB. Все тесты проходят (gofmt, go vet, go test ./... -race). Против реального WB я его не запускал: ваш старый процесс ещё работает и держит порт и файл состояния. Чтобы это заработало, остановите его и запустите заново.

Что было не так

WB ограничивает частоту запросов, примерно 1 в секунду. Для старой версии это не было ограничением: она слала следующий PUT через ~120 мс после успешного, получала 429, а после четырёх таких подряд WB банил её на 60 секунд.
Из-за этого уходило около 4 остатков в минуту вместо возможных ~50.
Чтение остатков шло мимо ограничителя. Во время бана оно получало 429, молча пропускалось и продлевало бан.
Параллельность тут была ни при чём. Ограничитель считал запросы «в полёте», а лимит WB считает частоту.
Что изменено

Интервал между стартами запросов (internal/ratecontrol/aimd.go):
Он стартует с 1,2 с. После 429 с короткой подсказкой расширяется: не меньше подсказки WB плюс запас, и не меньше чем на 25%.
После серии успехов сжимается на 10%, не ниже минимума, так что сервис нащупывает потолок WB.
429 с подсказкой от 10 секунд считается баном: пауза на все запросы, но интервал при этом не «учится».
Чтение остатков (internal/syncengine/engine.go): оно идёт через тот же ограничитель. При 429 оно ждёт паузу и повторяется до 4 раз за проход.
Воркеры: не больше 8. Раньше 64 воркера брали задачи и ждали слот, поэтому на странице было «64 в полёте».
Настройки RATE_START_INTERVAL_MS, RATE_MIN_INTERVAL_MS, RATE_MAX_INTERVAL_MS описаны в .env.example. Новых значений в ваш .env добавлять не нужно, работают значения по умолчанию.
UI: в блоке сверху появилась плитка «Темп отправки» с текущим лимитом в минуту и обратным отсчётом паузы от WB.
Документация: решение записано в DECISIONS.md.
Чего ожидать

Скорость. Если лимит стенда действительно ~1 запрос/сек, это 50–55 остатков в минуту. 1800 товаров с приоритетом 1 разойдутся примерно за 35 минут. Быстрее не получится, и это потолок стенда, а не сервиса.
Первые минуты. Если WB ещё держит бан от старого процесса, ничего не уйдёт до окончания паузы. Плитка «Темп отправки» покажет, сколько осталось.
Редкие 429. Они будут, когда сервис пробует уменьшить интервал. Одиночные 429 нормальны. Настораживать должны серии подряд или паузы по 60 секунд.
Через 5–10 минут после перезапуска проверьте счётчик «Приоритет 1»: он должен ровно уменьшаться, примерно на 50 в минуту.

убери из ui все лишние поля, нужно видеть график, темп отправки, верхнюю панель со временем сейас и таймером чтения работы с файлом, кол-во в приоритетах, и другие рабочие не дублирующие поля
Show more
Bash
IN
python3 - <<'EOF'
p='internal/webui/webui.go'
s=open(p).read()
a=s.index('<div class="summary">')
b=s.index('</div>\n\n<form class="inline" method="post" action="/status/mode">')
new='''<div class="summary">
  <div>Последний проход<br><b>{{formatTime .Status.LastTickAt}}</b><span class="lg">длился {{formatDuration .Status.LastTickDuration}}</span></div>
  <div>Всего товаров<br><b>{{.Status.Counts.Total}}</b></div>
  <div>Требует внимания<br><b>{{.Status.Counts.Attention}}</b></div>
  <div>Склад<br><b>{{.Status.WarehouseID}}</b></div>
  <div>CSV<br><b>{{.Status.CSVStatus}}</b></div>
  <div>Каталог обновлён<br><b>{{formatTime .Status.CatalogLastRefresh}}</b></div>
'''
s=s[:a]+new+s[b:]
open(p,'w').write(s)
EOF
sed -i '' 's/^\.summary b{display:block;font-size:20px}/.summary b{display:block;font-size:18px}\n.summary .lg{display:block}/' internal/webui/webui.go
gofmt -w .; go vet ./... && go test ./... -race 2>&1 | grep -v "^ok\|no test files"; grep -n 'class="summary"' -A9 internal/webui/webui.go

OUT
392:<div class="summary">
393-  <div>Последний проход<br><b>{{formatTime .Status.LastTickAt}}</b><span class="lg">длился {{formatDuration .Status.LastTickDuration}}</span></div>
394-  <div>Всего товаров<br><b>{{.Status.Counts.Total}}</b></div>
395-  <div>Требует внимания<br><b>{{.Status.Counts.Attention}}</b></div>
396-  <div>Склад<br><b>{{.Status.WarehouseID}}</b></div>
397-  <div>CSV<br><b>{{.Status.CSVStatus}}</b></div>
398-  <div>Каталог обновлён<br><b>{{formatTime .Status.CatalogLastRefresh}}</b></div>
399-</div>
400-
401-<form class="inline" method="post" action="/status/mode">
[This command modified 1 file you've previously read: internal/webui/webui.go. Call Read before editing.]
Убрал из старой сводки всё, что дублирует верхнюю панель. Тесты проходят, в браузере страницу не открывал.

Удалено из сводки (всё это уже есть в живой панели сверху):

«Приоритет 1», «Приоритет 2» и «В полёте».
«Фактическая скорость, шт/мин»: она показана в плитке «Темп отправки».
«Лимит одновременных запросов»: после перехода на темп по интервалу это внутренняя деталь.
Отдельная плитка «Длительность прохода»: теперь это подпись «длился …» под временем последнего прохода.
Осталась компактная строка: последний проход, всего товаров, требует внимания, склад, статус CSV, время обновления каталога.

Без изменений: верхняя панель (часы, таймер чтения CSV, приоритеты 1 и 2, в полёте, темп отправки), график, переключатель режима, кнопка «Проверка», блоки «Пропущенные строки CSV» и «Требует внимания», таблица остатков с поиском.

Чтобы изменения появились, перезапустите сервис.
