package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"runtime/debug"
	"strings"

	"github.com/shemigami/civil-shed-service/internal/auth"
	"github.com/shemigami/civil-shed-service/internal/clock"
	"github.com/shemigami/civil-shed-service/internal/database"
	"github.com/shemigami/civil-shed-service/internal/env"
	"github.com/shemigami/civil-shed-service/internal/identity"
	"github.com/shemigami/civil-shed-service/internal/mail"
	"github.com/shemigami/civil-shed-service/internal/request"
	"github.com/shemigami/civil-shed-service/internal/version"

	"github.com/lmittmann/tint"
)

func main() {
	logger := newLogger(env.GetString("APP_ENV", "development"))
	// httpx.Logger falls back to the default logger outside a request.
	slog.SetDefault(logger)

	err := run(logger)
	if err != nil {
		trace := string(debug.Stack())
		logger.Error(err.Error(), "trace", trace)
		os.Exit(1)
	}
}

// newLogger uses coloured text output for local development and JSON
// everywhere else, so hosted log tooling can parse the fields.
func newLogger(appEnv string) *slog.Logger {
	if appEnv == "development" {
		return slog.New(tint.NewTextHandler(os.Stdout, &tint.Options{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

// devOTPSecret is the value shipped in .env.example. Fine locally, refused
// anywhere else.
const devOTPSecret = "dev-only-otp-secret-do-not-use-in-production"

type config struct {
	appEnv         string
	httpPort       int
	trustedProxies []netip.Prefix
	trustedOrigins []string
	// tls is set only for local HTTPS (mkcert). In production the proxy
	// terminates TLS and both fields stay empty.
	tls struct {
		certFile string
		keyFile  string
	}
	db struct {
		dsn         string
		automigrate bool
	}
	// otpSecret keys the HMAC of one-time sign-in codes.
	otpSecret string
	// mailDriver picks how email is sent: "log" (development only) for now.
	mailDriver string
}

type application struct {
	config config
	db     *database.DB
	logger *slog.Logger

	identity     *identity.Service
	identityHTTP *identity.Handler
	cookie       auth.Cookie
}

func run(logger *slog.Logger) error {
	var cfg config

	cfg.appEnv = env.GetString("APP_ENV", "development")
	cfg.httpPort = env.GetInt("HTTP_PORT", 6688)
	cfg.db.dsn = env.GetString("DB_DSN", "postgres://civilshed:civilshed@localhost:5433/civilshed?sslmode=disable")
	cfg.db.automigrate = env.GetBool("DB_AUTOMIGRATE", true)

	trustedProxies, err := request.ParsePrefixes(env.GetString("TRUSTED_PROXIES", ""))
	if err != nil {
		return fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	cfg.trustedProxies = trustedProxies

	// Same-origin requests are always allowed; this is only for extra origins
	// that may send state-changing requests (normally none).
	for origin := range strings.SplitSeq(env.GetString("TRUSTED_ORIGINS", ""), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			cfg.trustedOrigins = append(cfg.trustedOrigins, origin)
		}
	}

	cfg.tls.certFile = env.GetString("TLS_CERT_FILE", "")
	cfg.tls.keyFile = env.GetString("TLS_KEY_FILE", "")
	if (cfg.tls.certFile == "") != (cfg.tls.keyFile == "") {
		return fmt.Errorf("TLS_CERT_FILE and TLS_KEY_FILE must be set together")
	}
	for _, f := range []string{cfg.tls.certFile, cfg.tls.keyFile} {
		if _, err := os.Stat(f); f != "" && err != nil {
			return fmt.Errorf("TLS file %s: %w (run `make certs` to create local certificates)", f, err)
		}
	}

	cfg.otpSecret = env.GetString("OTP_SECRET", "")
	if len(cfg.otpSecret) < 32 {
		return fmt.Errorf("OTP_SECRET must be at least 32 characters (generate one with: openssl rand -hex 32)")
	}
	if cfg.otpSecret == devOTPSecret && cfg.appEnv != "development" {
		return fmt.Errorf("OTP_SECRET is the development value from .env.example; set a real one")
	}

	cfg.mailDriver = env.GetString("MAIL_DRIVER", "log")
	if cfg.mailDriver == "log" && cfg.appEnv != "development" {
		// The log mailer writes sign-in codes to the logs.
		return fmt.Errorf("MAIL_DRIVER=log is only allowed when APP_ENV=development")
	}

	showVersion := flag.Bool("version", false, "display version and exit")

	flag.Parse()

	if *showVersion {
		fmt.Printf("version: %s\n", version.Get())
		return nil
	}

	ctx := context.Background()

	db, err := database.New(ctx, cfg.db.dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	if cfg.db.automigrate {
		err = db.MigrateUp(ctx)
		if err != nil {
			return err
		}
	}

	var mailer mail.Mailer
	switch cfg.mailDriver {
	case "log":
		mailer = mail.LogMailer{Logger: logger}
	default:
		return fmt.Errorf("MAIL_DRIVER %q not supported yet", cfg.mailDriver)
	}

	clk := clock.Real{}
	cookie := auth.Cookie{Now: clk.Now}

	identitySvc, err := identity.NewService(db, clk, mailer, identity.Config{OTPSecret: []byte(cfg.otpSecret)})
	if err != nil {
		return err
	}
	identityHTTP := identity.NewHandler(identitySvc, cookie, cfg.trustedProxies)

	// Background housekeeping stops when run returns.
	bgCtx, stopBackground := context.WithCancel(ctx)
	defer stopBackground()
	identityHTTP.SweepLimits(bgCtx)

	app := &application{
		config:       cfg,
		db:           db,
		logger:       logger,
		identity:     identitySvc,
		identityHTTP: identityHTTP,
		cookie:       cookie,
	}

	return app.serveHTTP()
}
