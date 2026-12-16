package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/server/auth"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/server/incidents"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/server/mcp"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/server/meta"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/util"
	"github.com/andybalholm/brotli"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/puddle/v2"
	"github.com/nats-io/nats.go"
	"github.com/rs/cors"
	"github.com/valyala/bytebufferpool"
)

const DefaultDbUrl = "127.0.0.1:9000"

type StatsServer struct {
	dbUrl        string
	nameToDbPool sync.Map

	poolMutex sync.Mutex

	// shared by the BuildStore methods, see buildStoreConn
	buildsConnOnce sync.Once
	buildsConn     driver.Conn
	buildsConnErr  error
}

func Serve(dbUrl string, natsUrl string) error {
	if dbUrl == "" {
		dbUrl = DefaultDbUrl
	}

	dbpool, err := pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	dbpool.Config().MaxConns = 10
	if err != nil {
		return err
	}

	dispatcher := newIncidentDispatcher(dbpool)

	statsServer := &StatsServer{
		dbUrl: dbUrl,
	}

	prometheusMetrics := NewPrometheusMetrics()

	defer func() {
		statsServer.nameToDbPool.Range(func(_, pool any) bool {
			p, ok := pool.(*puddle.Pool[*ch.Client])
			if ok {
				p.Close()
			}
			return true
		})
	}()

	cacheManager := NewResponseCacheManager(prometheusMetrics)
	router := chi.NewRouter()

	disposer := util.NewDisposer()
	defer disposer.Dispose()
	if natsUrl != "" {
		err = listenNats(cacheManager, natsUrl, disposer)
		if err != nil {
			return err
		}
	} else {
		slog.Info("no nats server configured")
	}

	router.Use(prometheusMetrics.Middleware)
	// the form type is what the token endpoint and the consent page of the MCP sign-in take
	router.Use(middleware.AllowContentType("application/octet-stream", "application/json", "application/x-www-form-urlencoded"))
	router.Use(cors.New(cors.Options{
		AllowedOrigins: []string{"*"},
		AllowedMethods: []string{"GET", "POST", "PATCH", "DELETE"},
		AllowedHeaders: []string{"*"},
		// the incidents API answers its version in ETag, and the dashboard sends it back as If-Match
		ExposedHeaders: []string{"ETag", "Retry-After"},
		MaxAge:         50,
	}).Handler)
	router.Use(middleware.Heartbeat("/health-check"))
	router.Use(middleware.Recoverer)

	authConfig, err := auth.ConfigFromEnv()
	if err != nil {
		return err
	}
	authenticator := auth.NewAuthenticator(authConfig)
	var oauthServer *auth.OAuthServer
	if authenticator.OAuthEnabled() {
		oauthServer = auth.NewOAuthServer(authenticator, dbpool)
	}
	// Prometheus scrapes the pod itself, and the ingress answers 403 on this path
	// The measurements of quality incidents check their own service token (INCIDENT_RECOVERY_TOKENS).
	// The events of quality incidents check Detective's signature (INCIDENT_WEBHOOK_SECRET).
	isOpenPath := func(path string) bool {
		return path == "/api/metrics" || path == mcp.MeasurementsPath || path == incidents.EventsPath || auth.IsOAuthPath(path)
	}
	if authMiddleware := auth.Middleware(authenticator, isOpenPath); authMiddleware != nil {
		router.Use(authMiddleware)
	}
	slog.Info("authentication", "mode", authConfig.Mode, "spaceApplications", len(authConfig.SpaceApplications),
		"mcpSignIn", oauthServer != nil, "enforcedPaths", authConfig.EnforcedPaths)
	if oauthServer != nil {
		oauthServer.Register(router)
	}

	router.Handle("/api/metrics", prometheusMetrics.Handler())

	router.Get("/api/meta/degradations", CreateGetDegradationsHandler(dbpool))
	router.Post("/api/meta/degradations", CreateGetDegradationsHandler(dbpool))

	router.Route("/api/meta", func(r chi.Router) {
		r.Route("/accidents", func(r chi.Router) {
			r.Post("/*", meta.CreatePostAccidentRequestHandler(dbpool))
			r.Delete("/*", meta.CreateDeleteAccidentRequestHandler(dbpool))
			r.Get("/*", meta.CreateGetAccidentByIdHandler(dbpool))
		})
		r.Post("/getAccidents*", meta.CreateGetManyAccidentsRequestHandler(dbpool))
		r.Get("/description*", meta.CreateGetDescriptionRequestHandler(dbpool))
		r.Get("/projectsByOwner", meta.CreateGetProjectsByOwnerHandler(dbpool))
		r.Get("/ownerByProject", meta.CreateGetOwnerByProjectHandler(dbpool))
		r.Get("/projectOwners", meta.CreateGetProjectOwnersHandler(dbpool))
		r.Get("/codeOwnerChannels", meta.CreateGetCodeOwnerChannelsHandler())
		r.Get("/codeOwnerGroups", meta.CreateGetCodeOwnerGroupsHandler())
		r.Post("/accidentsAroundDate*", meta.CreateGetAccidentsAroundDateRequestHandler(dbpool))
		r.Post("/missingData", meta.CreatePostMissingDataRequestHandler(dbpool))
		r.Get("/detectorReportState", meta.CreateGetDetectorReportStateHandler(dbpool))
		r.Post("/detectorReportState", meta.CreatePostDetectorReportStateHandler(dbpool))
		r.Post("/grafanaViews", meta.CreatePostGrafanaViewHandler(dbpool))
		r.Get("/grafanaViews/uniqueUsers", meta.CreateGetGrafanaUniqueUsersHandler(dbpool))
		r.Route("/youtrack", func(r chi.Router) {
			r.Post("/createIssue", meta.CreatePostCreateIssueByAccident(dbpool))
			r.Post("/uploadAttachments", meta.CreatePostYoutrackUploadAttachments())
		})
		r.Route("/space", func(r chi.Router) {
			r.Post("/uploadAttachments", meta.CreatePostSpaceUploadAttachments(dbpool))
		})
		r.Route("/teamcity", func(r chi.Router) {
			r.Post("/startBisect", meta.CreatePostStartBisect())
			r.Get("/changes", meta.HandleGetTeamCityChanges())
			r.Get("/changesGap", meta.HandleGetTeamCityChangesGap())
			r.Get("/buildType", meta.HandleGetTeamCityBuildType())
			r.Get("/buildCounter", meta.HandleGetTeamCityBuildCounter())
			r.Get("/buildInfo", meta.HandleGetTeamCityBuildInfo())
			r.Get("/artifactsExist", meta.HandleGetTeamCityArtifactsExist())
			r.Post("/jaegerTrace", meta.CreatePostJaegerTrace())
		})
		r.Route("/llm/analyses", func(r chi.Router) {
			r.Post("/", meta.CreatePostStartLlmAnalysis(dbpool))
			r.Get("/", meta.CreateGetLlmAnalysisRuns(dbpool))
			r.Get("/list", meta.CreateGetLlmAnalysisList(dbpool))
			r.Get("/matches", meta.CreateGetLlmAnalysisMatches(dbpool, statsServer))
			r.Get("/{id}", meta.CreateGetLlmAnalysisById(dbpool))
			r.Patch("/{id}", meta.CreatePatchLlmAnalysisRun(dbpool, dispatcher.Finished))
			r.Post("/{id}/createIssue", meta.CreatePostCreateIssueByAnalysis(dbpool))
			r.Post("/{id}/linkIssue", meta.CreatePostLinkIssueByAnalysis(dbpool))
			r.Post("/{id}/feedback", meta.CreatePostAnalysisFeedback(dbpool))
			r.Get("/{id}/feedback", meta.CreateGetAnalysisFeedback(dbpool))
		})
	})

	router.Route("/api/auth", func(r chi.Router) {
		r.Route("/userinfo", func(r chi.Router) {
			r.Get("/*", auth.CreateGetUserInfoHandler())
		})
	})

	router.Post("/api/evaluateMetric*", statsServer.CreateProcessMetricDataHandler())
	router.Post("/api/compareByOwner", statsServer.CreateCompareByOwnerHandler(dbpool))

	measurements := mcp.MeasurementsConfig{
		Tokens: strings.Split(os.Getenv("INCIDENT_RECOVERY_TOKENS"), ","),
		CI:     strings.TrimSpace(os.Getenv("INCIDENT_CI_ID")),
	}
	lookups, err := mcp.Register(dbUrl, router.Handle, measurements)
	if err != nil {
		return err
	}
	if err := registerIncidents(router, authenticator, lookups, dispatcher); err != nil {
		return err
	}

	router.Group(func(r chi.Router) {
		compressor := middleware.NewCompressor(5)
		compressor.SetEncoder("br", func(w io.Writer, level int) io.Writer {
			return brotli.NewWriterV2(w, level)
		})
		r.Use(compressor.Handler)

		r.Route("/api/", func(r chi.Router) {
			r.Route("/v1", func(r chi.Router) {
				r.Handle("/load/*", cacheManager.CreateHandler(statsServer.handleLoadRequest))
			})
			r.Handle("/q/*", cacheManager.CreateHandler(statsServer.handleLoadRequestV2))
			r.Handle("/machineGroups/*", cacheManager.CreateHandler(statsServer.handleMachineGroups))
			r.Get("/machineGroup", statsServer.handleMachineGroupLookup)
			r.Handle("/compareBranches*", cacheManager.CreateHandler(statsServer.getBranchComparison))
			r.Handle("/compareModes*", cacheManager.CreateHandler(statsServer.getModeComparison))
			r.Handle("/zstd-dictionary/*", &CachingHandler{
				handler: func(_ *http.Request) (*bytebufferpool.ByteBuffer, bool, error) {
					return &bytebufferpool.ByteBuffer{B: util.ZstdDictionary}, false, nil
				},
				manager: cacheManager,
			})
		})
	})

	server := listenAndServe(util.GetEnv("SERVER_PORT", "9044"), router)
	slog.Info("started", "server", server.Addr, "clickhouse", dbUrl, "nats", natsUrl)

	waitUntilTerminated(server, 1*time.Minute)
	return nil
}

func (t *StatsServer) AcquireDatabase(ctx context.Context, name string) (*puddle.Resource[*ch.Client], error) {
	untypedPool, exists := t.nameToDbPool.Load(name)
	var pool *puddle.Pool[*ch.Client]
	var err error
	isCorrectPool := true
	if exists {
		pool, isCorrectPool = untypedPool.(*puddle.Pool[*ch.Client])
	} else {
		pool, err = createStoreForDatabaseUnderLock(name, t)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot create pool: %w", err)
	}
	if !isCorrectPool {
		return nil, errors.New("pool can't be casted to (*puddle.Pool[*ch.YoutrackClient])")
	}

	resource, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot acquire from pool: %w", err)
	}
	return resource, nil
}

func createStoreForDatabaseUnderLock(name string, t *StatsServer) (*puddle.Pool[*ch.Client], error) {
	t.poolMutex.Lock()
	defer t.poolMutex.Unlock()
	pool, err := puddle.NewPool(&puddle.Config[*ch.Client]{
		MaxSize: 16,
		Destructor: func(value *ch.Client) {
			_ = value.Close()
		},
		Constructor: func(ctx context.Context) (*ch.Client, error) {
			client, err := ch.Dial(ctx, ch.Options{
				Address:  t.dbUrl,
				Database: name,
				Settings: []ch.Setting{
					ch.SettingInt("readonly", 1),
					ch.SettingInt("max_query_size", 1000000),
					ch.SettingInt("max_memory_usage", 3221225472),
				},
			})
			return client, err
		},
	})
	if err == nil && pool != nil {
		t.nameToDbPool.Store(name, pool)
	}
	return pool, err
}

func listenNats(cacheManager *ResponseCacheManager, natsUrl string, disposer *util.Disposer) error {
	// wait when nats service will be deployed
	nc, err := nats.Connect(natsUrl, nats.Timeout(30*time.Second))
	if err != nil {
		return fmt.Errorf("can't connect to nats: %w", err)
	}

	ncSubscription, err := nc.Subscribe("server.clearCache", func(m *nats.Msg) {
		cacheManager.Clear()
		slog.Info("cache cleared", "sender", m.Data)
	})
	if err != nil {
		return fmt.Errorf("can't subscribe to nats: %w", err)
	}

	disposer.Add(func() {
		err := ncSubscription.Unsubscribe()
		if err != nil {
			slog.Error("cannot unsubscribe", "error", err)
		}
	})
	return nil
}

func listenAndServe(port string, mux http.Handler) *http.Server {
	// buffer size is 4096 https://github.com/golang/go/issues/13870
	server := &http.Server{
		Addr:    ":" + port,
		Handler: mux,

		ReadTimeout:  300 * time.Second,
		WriteTimeout: 300 * time.Second,

		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}

	go func() {
		err := server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			slog.Debug("server closed")
		} else {
			slog.Error("cannot serve", "error", err, "port", port)
			os.Exit(1)
		}
	}()

	return server
}

func waitUntilTerminated(server *http.Server, shutdownTimeout time.Duration) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	slog.Info("terminating", "cause", context.Cause(ctx))

	shutdownHttpServer(server, shutdownTimeout)
}

func shutdownHttpServer(server *http.Server, shutdownTimeout time.Duration) {
	if server == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	slog.Info("shutdown server", "timeout", shutdownTimeout)
	start := time.Now()
	err := server.Shutdown(ctx)
	if err != nil {
		slog.Error("cannot shutdown server", "error", err)
		return
	}

	slog.Info("server is shutdown", "duration", time.Since(start))
}

// registerIncidents mounts the gateway to Detective's quality incidents when it is configured (incidents.ConfigFromEnv).
// newIncidentDispatcher runs the investigations of IJ Perf's points as LLM analyses; it reports to Detective with the
// producer token, so it does nothing without one.
func newIncidentDispatcher(dbpool *pgxpool.Pool) *incidents.Dispatcher {
	producer, _ := contract.ProducerFromEnv()
	return &incidents.Dispatcher{
		Producer: producer,
		Store:    incidents.PgAnalysisStore{DB: dbpool},
		Start: func(ctx context.Context, request meta.LLMAnalysisRequest) (int, error) {
			run, _, err := meta.StartLlmAnalysis(ctx, dbpool, request, "")
			return run.Id, err
		},
		Read: func(ctx context.Context, id int) (*meta.LlmAnalysisDetails, error) {
			return meta.GetLlmAnalysis(ctx, dbpool, id)
		},
		DashboardURL: strings.TrimRight(contract.EnvOr("INCIDENT_DASHBOARD_URL", "https://ij-perf.labs.jb.gg"), "/"),
	}
}

func registerIncidents(router chi.Router, authenticator *auth.Authenticator, lookups contract.Lookups, dispatcher *incidents.Dispatcher) error {
	config, enabled, err := incidents.ConfigFromEnv()
	if err != nil {
		return err
	}
	slog.Info("quality incidents gateway", "enabled", enabled, "detective", config.DetectiveURL, "localUser", config.LocalUser != "")
	if !enabled {
		return nil
	}
	identify := func(r *http.Request) (string, error) {
		identity, err := authenticator.Authenticate(r)
		if err != nil {
			return "", err
		}
		if identity.Kind == "space-application" {
			return "", errors.New("an application cannot act on incidents for a person")
		}
		return identity.Name, nil
	}
	handler := incidents.Handler(config, identify)
	router.Handle(incidents.Path, handler)
	router.Handle(incidents.Path+"/*", handler)
	if producer, ok := contract.ProducerFromEnv(); ok {
		router.Handle(incidents.ObservePath, incidents.ObserveHandler(config, producer, lookups.Runs, identify))
		router.Handle(incidents.PointPath, incidents.PointHandler(config, producer, lookups.Runs, identify))
		router.Handle(incidents.MarkersPath, incidents.MarkersHandler(config, producer, lookups.Lanes, identify))
		if secret := incidents.WebhookSecretFromEnv(); len(secret) > 0 {
			router.Handle(incidents.EventsPath, incidents.EventsHandler(secret, dispatcher))
		}
	}
	return nil
}
