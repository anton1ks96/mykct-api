package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"firebase.google.com/go/v4/messaging"
	attendancehandler "github.com/anton1ks96/mykct-api/internal/attendance/handler"
	attendanceportal "github.com/anton1ks96/mykct-api/internal/attendance/repository/portal"
	attendancepg "github.com/anton1ks96/mykct-api/internal/attendance/repository/postgres"
	attendanceservice "github.com/anton1ks96/mykct-api/internal/attendance/service"
	authhandler "github.com/anton1ks96/mykct-api/internal/auth/handler"
	authldap "github.com/anton1ks96/mykct-api/internal/auth/repository/ldap"
	authpg "github.com/anton1ks96/mykct-api/internal/auth/repository/postgres"
	authservice "github.com/anton1ks96/mykct-api/internal/auth/service"
	chathandler "github.com/anton1ks96/mykct-api/internal/chat/handler"
	chathub "github.com/anton1ks96/mykct-api/internal/chat/hub"
	chatrepository "github.com/anton1ks96/mykct-api/internal/chat/repository"
	chatpg "github.com/anton1ks96/mykct-api/internal/chat/repository/postgres"
	chats3 "github.com/anton1ks96/mykct-api/internal/chat/repository/s3"
	chatservice "github.com/anton1ks96/mykct-api/internal/chat/service"
	notificationhandler "github.com/anton1ks96/mykct-api/internal/notification/handler"
	notificationpg "github.com/anton1ks96/mykct-api/internal/notification/repository/postgres"
	notificationservice "github.com/anton1ks96/mykct-api/internal/notification/service"
	performancehandler "github.com/anton1ks96/mykct-api/internal/performance/handler"
	performanceportal "github.com/anton1ks96/mykct-api/internal/performance/repository/portal"
	performanceservice "github.com/anton1ks96/mykct-api/internal/performance/service"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/platform/router"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	redminehandler "github.com/anton1ks96/mykct-api/internal/redmine/handler"
	redminepg "github.com/anton1ks96/mykct-api/internal/redmine/repository/postgres"
	redminerest "github.com/anton1ks96/mykct-api/internal/redmine/repository/rest"
	redmineservice "github.com/anton1ks96/mykct-api/internal/redmine/service"
	schedulehandler "github.com/anton1ks96/mykct-api/internal/schedule/handler"
	scheduleportal "github.com/anton1ks96/mykct-api/internal/schedule/repository/portal"
	schedulepg "github.com/anton1ks96/mykct-api/internal/schedule/repository/postgres"
	scheduleservice "github.com/anton1ks96/mykct-api/internal/schedule/service"
	"github.com/anton1ks96/mykct-api/internal/server"
	"github.com/anton1ks96/mykct-api/migrations"
	"github.com/anton1ks96/mykct-api/pkg/database/postgres"
	pkgfirebase "github.com/anton1ks96/mykct-api/pkg/firebase"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	pkgs3 "github.com/anton1ks96/mykct-api/pkg/s3"
	"github.com/anton1ks96/mykct-api/pkg/sealbox"
	pkgsentry "github.com/anton1ks96/mykct-api/pkg/sentry"
	"github.com/gin-gonic/gin"
)

// Поток событий чатов: буфер на поток и heartbeat. Клиент ждёт данных 30 с,
// ping раз в 15 с держит поток живым и через прокси. Push о сообщениях шлют
// несколько воркеров: один медленный ответ FCM не копит очередь.
const (
	chatStreamBuffer = 64
	chatStreamPing   = 15 * time.Second
	chatPushWorkers  = 4
)

// Привязка Redmine: очередь паролей после входа и воркеры, которые ходят с ними
// в Redmine. Входы редки, двух воркеров хватает с запасом.
const (
	redmineLinkQueueSize = 64
	redmineLinkers       = 2
)

// main - точка входа. Весь DI собирается здесь, в порядке зависимостей.
func main() {
	cfg, err := config.Init()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	logger.Init(cfg.Service.Name, cfg.Logger.MinLevel, cfg.Logger.Pretty)

	logger.Info().Str("service", cfg.Service.Name).Msg("starting service")

	if cfg.Logger.MinLevel != "debug" {
		gin.SetMode(gin.ReleaseMode)
	}

	// Sentry (опционально)
	if cfg.Sentry.DSN != "" {
		err := pkgsentry.InitWithOptions(pkgsentry.Options{
			DSN:              cfg.Sentry.DSN,
			Environment:      cfg.Sentry.Environment,
			TracesSampleRate: cfg.Sentry.TracesSampleRate,
			Debug:            cfg.Sentry.Debug,
		})
		if err != nil {
			logger.Warn().Err(err).Msg("failed to initialize Sentry, continuing without it")
		} else {
			defer pkgsentry.Close()
			logger.EnableSentryHook()
			logger.Info().Msg("Sentry enabled")
		}
	} else {
		logger.Info().Msg("Sentry DSN not provided, running without Sentry")
	}

	// PostgreSQL
	db, err := postgres.NewClient(cfg)
	if err != nil {
		logger.Fatal().Err(err).Msg("failed to connect to PostgreSQL")
	}
	defer postgres.Close(db)

	if err := postgres.RunMigrations(db, migrations.FS); err != nil {
		logger.Fatal().Err(err).Msg("failed to run migrations")
	}

	// Rate limiter
	rateLimiter := middleware.NewRateLimiter(cfg.RateLimit)
	defer rateLimiter.Close()

	// Контекст фоновой работы создаётся до модулей: по нему же закрываются
	// потоки событий, иначе srv.Shutdown ждал бы их до SHUTDOWN_TIMEOUT
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	var workers sync.WaitGroup

	// Модуль аутентификации
	if cfg.Auth.TestMode {
		logger.Warn().Msg("AUTH_TEST_MODE is enabled, LDAP is bypassed with a stub user")
	}

	authSessions := authpg.NewSessionRepository(db)
	authDirectory := authldap.NewDirectory(cfg.LDAP)
	// Очередь привязки Redmine нужна auth уже при входе, поэтому заводится раньше
	// модуля. Интерфейс заполняется только включённым Redmine, как notifier
	redmineLinks := redmineservice.NewLinkQueue(redmineLinkQueueSize)
	var signInObserver authservice.SignInObserver
	if cfg.Redmine.Enabled {
		signInObserver = redmineLinks
	}
	authSvc := authservice.NewService(authDirectory, authSessions, cfg.Auth, signInObserver)
	authAPI := authhandler.NewHandler(authSvc, rateLimiter)

	// Модуль уведомлений. Без ключа Firebase устройства регистрируются, но
	// рассылки нет: notifier остаётся nil, и воркер расписания её не зовёт
	var fcmClient *messaging.Client
	if cfg.Push.CredentialsPath != "" {
		fcmClient, err = pkgfirebase.NewMessagingClient(context.Background(), cfg.Push.CredentialsPath)
		if err != nil {
			logger.Fatal().Err(err).Msg("failed to init FCM")
		}
		logger.Info().Msg("push notifications enabled")
	} else {
		logger.Info().Msg("FCM_CREDENTIALS_PATH not provided, push notifications are disabled")
	}

	notificationDevices := notificationpg.NewDeviceRepository(db)
	notificationSvc := notificationservice.NewService(notificationDevices, fcmClient)
	notificationAPI := notificationhandler.NewHandler(notificationSvc, authAPI.Auth())

	// Интерфейс заполняется только живым клиентом: *Service с nil внутри дал
	// бы непустой интерфейс, и воркер слал бы в выключенную рассылку
	var scheduleNotifier scheduleservice.Notifier
	if fcmClient != nil {
		scheduleNotifier = notificationSvc
	}

	// Модуль расписания
	schedulePortal := scheduleportal.NewClient(cfg.Schedule)
	scheduleSnapshots := schedulepg.NewSnapshotRepository(db, cfg.Schedule.CacheTTL)
	scheduleStates := schedulepg.NewWeekStateRepository(db, cfg.Schedule.Watch.StateTTL)
	scheduleTracked := schedulepg.NewTrackedGroupRepository(db)
	scheduleChanges := schedulepg.NewChangeRepository(db, cfg.Schedule.Watch.StateTTL)
	scheduleSvc := scheduleservice.NewService(schedulePortal, scheduleSnapshots, scheduleStates,
		scheduleTracked, scheduleChanges, authSvc, scheduleNotifier, cfg.Schedule.Watch)
	scheduleAPI := schedulehandler.NewHandler(scheduleSvc, cfg.Schedule.Enabled)

	// Модуль посещаемости
	attendancePortal := attendanceportal.NewClient(cfg.Attendance)
	attendanceLeaderboard := attendancepg.NewLeaderboardRepository(db)
	attendanceSvc := attendanceservice.NewService(attendancePortal, attendanceLeaderboard, authSvc,
		cfg.Attendance.Leaderboard)
	attendanceAPI := attendancehandler.NewHandler(attendanceSvc, authAPI.Auth(), rateLimiter,
		cfg.Attendance)

	// Модуль успеваемости
	performancePortal := performanceportal.NewClient(cfg.Performance)
	performanceSvc := performanceservice.NewService(performancePortal)
	performanceAPI := performancehandler.NewHandler(performanceSvc, authAPI.Auth(), cfg.Performance.Enabled)

	// Модуль чатов. Хранилище вложений поднимается только с включёнными чатами:
	// без них ключей S3 в конфиге нет. Интерфейс заполняется только живым
	// хранилищем, как notifier расписания. Бакет готовится в фоне: недоступный
	// MinIO ломает вложения, а не весь API
	var chatStorage chatrepository.Storage
	if cfg.Chat.Enabled {
		s3Clients, err := pkgs3.NewClients(cfg.S3)
		if err != nil {
			logger.Fatal().Err(err).Msg("failed to init S3 clients")
		}
		chatStorage = chats3.NewStorage(s3Clients)

		workers.Add(1)
		go func() {
			defer workers.Done()
			s3Clients.PrepareBucket(workerCtx, cfg.S3.Region, chatservice.UploadPrefix)
		}()
	}

	chatChats := chatpg.NewChatRepository(db)
	chatMessages := chatpg.NewMessageRepository(db)
	chatAttachments := chatpg.NewAttachmentRepository(db)
	chatEvents := chathub.New(chatStreamBuffer, cfg.Chat.StreamsPerUser)
	// Как у расписания: интерфейс заполняется только живой рассылкой
	var chatNotifier chatservice.Notifier
	if fcmClient != nil {
		chatNotifier = notificationSvc
	}
	chatSvc := chatservice.NewService(chatChats, chatMessages, chatAttachments, chatStorage, chatEvents,
		chatNotifier, cfg.Chat)
	chatAPI := chathandler.NewHandler(chatSvc, authAPI.Auth(), rateLimiter, cfg.Chat,
		chathandler.StreamOptions{
			PingInterval: chatStreamPing,
			WriteTimeout: cfg.Server.WriteTimeout,
			Shutdown:     workerCtx.Done(),
		})
	// У потока свой лимит открытий по пользователю, общий по IP ему не нужен
	rateLimiter.ExemptFromIPLimit("/api/mykct/v1/chats/stream")

	// Модуль Redmine. Ключи API лежат в базе зашифрованными; у выключенного модуля
	// секрета нет, и шифровать нечего
	var redmineSealer redmineservice.Sealer
	if cfg.Redmine.Enabled {
		box, err := sealbox.New(cfg.Redmine.KeySecret)
		if err != nil {
			logger.Fatal().Err(err).Msg("failed to init redmine key encryption")
		}
		redmineSealer = box
	}
	redmineAccounts := redminepg.NewAccountRepository(db)
	redmineNotifications := redminepg.NewNotificationRepository(db)
	// Как у чатов: интерфейс заполняется только живой рассылкой
	var redmineNotifier redmineservice.Notifier
	if fcmClient != nil {
		redmineNotifier = notificationSvc
	}
	redmineSvc := redmineservice.NewService(redmineAccounts, redmineNotifications, redminerest.NewClient(cfg.Redmine),
		redmineSealer, redmineLinks, authSvc, redmineNotifier, cfg.Redmine)
	redmineAPI := redminehandler.NewHandler(redmineSvc, authAPI.Auth(), rateLimiter, cfg.Redmine.Enabled)

	// Роутер и сервер
	r := router.NewRouter(cfg, rateLimiter, authAPI, scheduleAPI, attendanceAPI, performanceAPI,
		notificationAPI, chatAPI, redmineAPI)

	engine, err := r.InitRoutes()
	if err != nil {
		logger.Fatal().Err(err).Msg("failed to init routes")
	}
	srv := server.NewServer(cfg, engine)

	// Брошенные вложения чистятся вместе с файлами, а файлов без чатов нет
	cleaners := []postgres.ExpiryCleaner{authSessions, scheduleSnapshots, scheduleStates, scheduleChanges}
	if cfg.Chat.Enabled {
		cleaners = append(cleaners, chatSvc)
	}
	// Ключи Redmine и тексты push чистятся и у выключенного модуля: таблицы есть всегда
	cleaners = append(cleaners, redmineAccounts, redmineNotifications)

	workers.Add(1)
	go func() {
		defer workers.Done()
		postgres.RunCleanup(workerCtx, cfg.Postgres.CleanupInterval, cleaners...)
	}()

	// Push гасят после HTTP: запросы, которые ещё дренируются при остановке,
	// тоже ставят их в очередь
	pushCtx, stopPushes := context.WithCancel(context.Background())
	defer stopPushes()
	if cfg.Chat.Enabled && chatNotifier != nil {
		for range chatPushWorkers {
			workers.Add(1)
			go func() {
				defer workers.Done()
				chatSvc.RunPushDispatcher(pushCtx)
			}()
		}
	}

	if cfg.Redmine.Enabled {
		for range redmineLinkers {
			workers.Add(1)
			go func() {
				defer workers.Done()
				redmineSvc.RunLinker(workerCtx)
			}()
		}
	}

	// Опрос Redmine нужен только ради push: без рассылки ходить незачем
	if cfg.Redmine.Enabled && redmineNotifier != nil {
		workers.Add(1)
		go func() {
			defer workers.Done()
			redmineSvc.RunWatcher(workerCtx)
		}()
	} else {
		logger.Info().Msg("redmine watcher is disabled")
	}

	// Воркеры гаснут вместе с фичей: ходить на портал ради выключенного незачем
	if cfg.Schedule.Enabled && cfg.Schedule.Watch.Enabled {
		workers.Add(1)
		go func() {
			defer workers.Done()
			scheduleSvc.RunScheduleWatcher(workerCtx)
		}()
	} else {
		logger.Info().Msg("schedule watcher is disabled")
	}

	if cfg.Attendance.StreakEnabled && cfg.Attendance.Leaderboard.Enabled {
		workers.Add(1)
		go func() {
			defer workers.Done()
			attendanceSvc.RunLeaderboardWorker(workerCtx)
		}()
	} else {
		logger.Info().Msg("attendance leaderboard is disabled")
	}

	go func() {
		if err := srv.Run(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatal().Err(err).Msg("failed to run HTTP server")
		}
	}()

	logger.Info().Str("service", cfg.Service.Name).Str("port", cfg.Server.Port).Msg("service started")

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Info().Dur("timeout", cfg.Server.ShutdownTimeout).Msg("shutting down server")

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancelShutdown()
	stopWorkers()

	var stopping sync.WaitGroup
	stopping.Add(2)
	go func() {
		defer stopping.Done()
		if err := srv.Stop(shutdownCtx); err != nil {
			logger.Warn().Err(err).Msg("HTTP server did not drain gracefully")
		}
		stopPushes()
	}()
	go func() {
		defer stopping.Done()
		workers.Wait()
		logger.Info().Msg("background workers stopped")
	}()

	stopped := make(chan struct{})
	go func() {
		stopping.Wait()
		close(stopped)
	}()

	select {
	case <-stopped:
		logger.Info().Msg("server exited")
	case <-shutdownCtx.Done():
		logger.Warn().Dur("timeout", cfg.Server.ShutdownTimeout).
			Msg("shutdown budget exhausted, exiting with workers still running")
	}
}
