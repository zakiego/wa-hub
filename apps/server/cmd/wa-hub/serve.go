package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/zakiego/wa-hub/internal/access"
	"github.com/zakiego/wa-hub/internal/accounts"
	"github.com/zakiego/wa-hub/internal/db"
	"github.com/zakiego/wa-hub/internal/httpapi"
	"github.com/zakiego/wa-hub/internal/hubdb"
	"github.com/zakiego/wa-hub/internal/oauth"
	"github.com/zakiego/wa-hub/internal/objects"
	"github.com/zakiego/wa-hub/internal/pairing"
	"github.com/zakiego/wa-hub/internal/queries"
	"github.com/zakiego/wa-hub/internal/reader"
	"github.com/zakiego/wa-hub/internal/tokens"
)

func init() {
	commands["serve"] = func(args []string) int {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		cwd, _ := os.Getwd()
		return runServe(ctx, serveEnv{getenv: os.Getenv, cwd: cwd, out: os.Stdout, listen: net.Listen})
	}
}

type serveEnv struct {
	getenv func(string) string
	cwd    string
	out    io.Writer
	listen func(network, addr string) (net.Listener, error)
}

func nowMs() int64 { return time.Now().UnixMilli() }

func sleepMs(ctx context.Context, ms int64) error {
	t := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// servePort is `Number(env.PORT) || 3000`.
func servePort(getenv func(string) string) int {
	if v, ok := queries.Num(getenv("PORT")); ok && v > 0 && v < 65536 && v == float64(int(v)) {
		return int(v)
	}
	return 3000
}

// runServe is the app container: REST, MCP and the dashboard over every
// account in hub.db (ADR 0012), until ctx ends.
//
// Env:
//
//	WA_HUB_TOKENS      the token file, else the Docker secret
//	                    /run/secrets/wa-hub-tokens; none means /v1 and /mcp answer 503
//	ACCESS_TEAM_DOMAIN, ACCESS_AUD, ACCESS_EMAILS
//	                    Cloudflare Access for /app/api; unset turns /app/api off
//	WA_HUB_DEV_IDENTITY dev only: an email /app/api trusts without Access
//	CF_AI_ACCOUNT_ID, CF_AI_TOKEN (or the secret cf-ai-token)
//	                    Workers AI for MCP get_media's documents and voice notes
//	WA_HUB_WEB_DIR      the built dashboard (apps/app/dist); served at /app when it holds index.html
//	PORT                default 3000
//	HOST                default 0.0.0.0
//	LUMBUNG_URL         the engine's base URL, for the accounts kept in Lumbung.
//	                    Unset: every archive is local files under DATA_DIR/<account>/.
//	LUMBUNG_TOKEN_<ID>  per account, else the Docker secret /run/secrets/lumbung-token-<id>
//	DATA_DIR            default /data. Holds hub.db (the accounts and API keys),
//	                    oauth.db, and the archives kept in local files
//	WA_HUB_PUBLIC_URL   the origin MCP clients reach, like https://wa-hub.zakiego.com,
//	                    for OAuth's metadata. Unset: taken from each request
//	WA_HUB_OAUTH        off turns OAuth for /mcp off. It is on whenever Access
//	                    (or the dev identity) is, since the consent page needs it
func runServe(ctx context.Context, env serveEnv) int {
	getenv := env.getenv
	logger := log.New(env.out, "", 0)
	log.SetOutput(env.out)
	log.SetFlags(0)
	dataDir := dataDir(getenv, env.cwd)
	// The app's own database: the accounts (ADR 0012) and the API keys.
	hub, err := hubdb.Open(ctx, filepath.Join(dataDir, "hub.db"), nowMs)
	if err != nil {
		logger.Printf("[app] %v", err)
		return 1
	}
	defer hub.Close()
	if err := importAddedFile(ctx, hub, dataDir, logger.Printf); err != nil {
		logger.Printf("[app] %v", err)
		return 1
	}
	list, err := hub.Accounts(ctx)
	if err != nil {
		logger.Printf("[app] %v", err)
		return 1
	}
	openAccount := func(ctx context.Context, a accounts.Account) (httpapi.AccountCtx, error) {
		cfg := db.ConfigFor(getenv, a, "")
		cfg.Now, cfg.Sleep = nowMs, sleepMs
		d, err := db.Open(ctx, cfg, a.ID, a.Label)
		if err != nil {
			return httpapi.AccountCtx{}, err
		}
		return httpapi.AccountCtx{Account: a, DB: d, Objects: objects.For(getenv, a)}, nil
	}
	set := httpapi.NewAccountSet(nil)
	// An account whose archive doesn't open is left out and tried again by
	// syncLoop, so one bad token never keeps the dashboard down.
	if err := set.Sync(ctx, list, openAccount, 0); err != nil {
		logger.Printf("[app] %v", err)
	}
	defer func() {
		for _, c := range set.List() {
			c.DB.Close()
		}
	}()
	tokenFile := getenv("WA_HUB_TOKENS")
	if tokenFile == "" {
		tokenFile = "/run/secrets/wa-hub-tokens"
	}
	acc := access.FromEnv(getenv, nowMs)
	dev := ""
	if acc == nil {
		dev = getenv("WA_HUB_DEV_IDENTITY")
	}
	var store *oauth.Store
	if (acc != nil || dev != "") && getenv("WA_HUB_OAUTH") != "off" {
		store, err = oauth.Open(ctx, filepath.Join(dataDir, "oauth.db"))
		if err != nil {
			logger.Printf("[app] %v", err)
			return 1
		}
		defer store.Close()
	}
	var web fs.FS
	if dir := getenv("WA_HUB_WEB_DIR"); dir != "" {
		if st, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !st.IsDir() {
			web = os.DirFS(dir)
		}
	}
	opts := httpapi.Options{
		Set:         set,
		Tokens:      tokens.File(tokenFile),
		Access:      acc,
		DevIdentity: dev,
		Reader:      reader.FromEnv(getenv, nil),
		Web:         web,
		OAuth:       store,
		Hub:         hub,
		PublicURL:   getenv("WA_HUB_PUBLIC_URL"),
		Now:         nowMs,
		Log:         func(l string) { logger.Println(l) },
	}
	// Managing accounts is the dashboard's alone, like pairing.
	if acc != nil || dev != "" {
		opts.OpenAccount = openAccount
		opts.HasData = func(id string) bool {
			_, err := os.Stat(filepath.Join(dataDir, id))
			return err == nil
		}
	}
	handler, err := httpapi.New(opts)
	if err != nil {
		logger.Printf("[app] %v", err)
		return 1
	}
	host := getenv("HOST")
	if host == "" {
		host = "0.0.0.0"
	}
	ln, err := env.listen("tcp", net.JoinHostPort(host, strconv.Itoa(servePort(getenv))))
	if err != nil {
		logger.Printf("[app] %v", err)
		return 1
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	addr := ln.Addr().(*net.TCPAddr)
	logger.Printf("[app] listening on %s:%d", addr.IP, addr.Port)
	ctxs := set.List()
	for _, c := range ctxs {
		logger.Printf("[app] %s: database %s; media %s", c.Account.ID, c.DB.Label(), c.Objects.Label())
	}
	if len(list) == 0 {
		logger.Printf("[app] no accounts yet: add one from the dashboard")
	}
	logger.Printf("[app] accounts: %s", filepath.Join(dataDir, "hub.db"))
	tokensSeen := "none"
	if _, err := os.Stat(tokenFile); err == nil {
		tokensSeen = tokenFile
	}
	accessState := "off"
	switch {
	case acc != nil:
		accessState = "on"
	case getenv("WA_HUB_DEV_IDENTITY") != "":
		accessState = "dev identity"
	}
	dashboard := "not built"
	if web != nil {
		dashboard = getenv("WA_HUB_WEB_DIR")
	}
	logger.Printf("[app] tokens: %s; access: %s", tokensSeen, accessState)
	logger.Printf("[app] dashboard: %s", dashboard)
	if store != nil {
		pub := getenv("WA_HUB_PUBLIC_URL")
		if pub == "" {
			pub = "from each request"
		}
		logger.Printf("[app] oauth: on, public url %s", pub)
	} else {
		logger.Printf("[app] oauth: off")
	}
	for _, c := range ctxs {
		if c.Account.Policy.Send {
			logger.Printf("[app] %s: sending on", c.Account.ID)
		}
	}

	// A pair request no ingest took (stopped, or polling off) still has its
	// number cleared once it runs out, whether or not anyone opens the page.
	go sweepPairs(ctx, set, logger.Printf)
	go syncLoop(ctx, hub, set, openAccount, logger.Printf)

	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("[app] %v", err)
			return 1
		}
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}
	return 0
}

// SyncEvery is how often the app reads the accounts in hub.db again, for the
// changes made outside it (`wa-hub accounts import`) and the archives that
// didn't open before. The dashboard's own changes apply at once.
const SyncEvery = 5 * time.Second

func syncLoop(ctx context.Context, hub *hubdb.Store, set *httpapi.AccountSet, open httpapi.OpenFunc, logf func(string, ...any)) {
	t := time.NewTicker(SyncEvery)
	defer t.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			list, err := hub.Accounts(ctx)
			if err == nil {
				err = set.Sync(ctx, list, open, 0)
			}
			// The same failure every 5 s is logged once.
			msg := ""
			if err != nil && ctx.Err() == nil {
				msg = err.Error()
			}
			if msg != "" && msg != last {
				logf("[app] accounts: %s", msg)
			}
			last = msg
		}
	}
}

// importAddedFile moves the accounts made from the dashboard before ADR 0012,
// in DATA_DIR/accounts.added.json, into hub.db once, then renames the file
// so it is never read again. They keep their archive in local files.
func importAddedFile(ctx context.Context, hub *hubdb.Store, dataDir string, logf func(string, ...any)) error {
	path := filepath.Join(dataDir, "accounts.added.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	list, err := importList(b, true)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, a := range list {
		a.Lumbung = false
		added, err := hub.ImportAccount(ctx, a)
		if err != nil {
			return err
		}
		if added {
			logf("[app] %s: moved from %s into hub.db", a.ID, path)
		}
	}
	return os.Rename(path, path+".imported")
}

func sweepPairs(ctx context.Context, set *httpapi.AccountSet, logf func(string, ...any)) {
	t := time.NewTicker(time.Duration(pairing.PollMs) * 12 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, c := range set.List() {
				if _, err := pairing.Sweep(ctx, c.DB, c.Account.ID, nowMs()); err != nil && ctx.Err() == nil {
					logf("[app] %s: pair request sweep: %v", c.Account.ID, err)
				}
			}
		}
	}
}
