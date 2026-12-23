package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/sistematlan/damp/dashboard/internal"
)

//go:embed web/*
var webFS embed.FS

func recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				log.Printf("[PANIC ERROR] %v\nStack: %s", err, debug.Stack())
				if r.Header.Get("Accept") == "text/event-stream" {
					fmt.Fprintf(w, "event: error\ndata: Internal server error\n\n")
					return
				}
				http.Error(w, "Internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func configuredDashboardHosts() map[string]bool {
	tld := strings.ToLower(strings.TrimSpace(os.Getenv("DAMP_TLD")))
	if tld == "" {
		tld = "test"
	}
	hosts := map[string]bool{
		"localhost":       true,
		"127.0.0.1":       true,
		"::1":             true,
		"damp-dashboard":  true,
		"damp." + tld:     true,
		"damp.localhost":  true,
	}
	if customDomain := strings.ToLower(strings.TrimSpace(os.Getenv("DAMP_DOMAIN"))); customDomain != "" {
		hosts[customDomain] = true
	}
	if bind := strings.ToLower(strings.TrimSpace(os.Getenv("DAMP_BIND"))); bind != "" && bind != "0.0.0.0" {
		hosts[bind] = true
	}
	return hosts
}

func stripHostPort(hostport string) string {
	hostport = strings.TrimSpace(strings.ToLower(hostport))
	if hostport == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}

func isAllowedHost(hostHeader string) bool {
	h := stripHostPort(hostHeader)
	if h == "" {
		return false
	}
	return configuredDashboardHosts()[h]
}

func isLocalOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
	return configuredDashboardHosts()[host]
}

func checkDashboardToken(r *http.Request) bool {
	expected := strings.TrimSpace(os.Getenv("DAMP_DASHBOARD_TOKEN"))
	if expected == "" {
		return true
	}
	candidate := ""
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		candidate = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if candidate == "" {
		candidate = strings.TrimSpace(r.Header.Get("X-Damp-Token"))
	}
	if candidate == "" {
		if c, err := r.Cookie("damp_token"); err == nil {
			candidate = strings.TrimSpace(c.Value)
		}
	}
	if candidate == "" {
		candidate = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1
}

func securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Prevent DNS-rebinding attacks against local API endpoints
		if r.Host != "" && !isAllowedHost(r.Host) {
			http.Error(w, "Host not allowed", http.StatusForbidden)
			return
		}

		origin := r.Header.Get("Origin")
		if origin != "" {
			if !isLocalOrigin(origin) {
				http.Error(w, "Origin not allowed", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Damp-Token")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if strings.HasPrefix(r.URL.Path, "/api/") && !checkDashboardToken(r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Authentication token required (DAMP_DASHBOARD_TOKEN)"}`))
			return
		}

		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		log.Printf("%s %s %d %v", r.Method, r.URL.Path, sw.status, time.Since(start))
	})
}

func main() {
	port := os.Getenv("DASHBOARD_PORT")
	if port == "" {
		port = "9000"
	}

	dbPass := os.Getenv("DB_ROOT_PASSWORD")
	if dbPass == "" {
		log.Fatal("DB_ROOT_PASSWORD environment variable is required")
	}

	dockerClient, err := internal.NewDockerClient()
	if err != nil {
		log.Fatalf("Failed to connect to Docker: %v", err)
	}

	dbHost := os.Getenv("DB_HOST")
	if dbHost == "" {
		dbHost = "damp-db"
	}
	dbClient := internal.NewDatabaseClient(dbHost, dbPass)

	pgHost := os.Getenv("PG_HOST")
	if pgHost == "" {
		pgHost = "damp-postgres"
	}
	pgClient := internal.NewPostgresClient(pgHost, dbPass)

	redisHost := os.Getenv("REDIS_HOST")
	if redisHost == "" {
		redisHost = "damp-redis"
	}

	dampDir := os.Getenv("DAMP_DIR")
	if dampDir == "" {
		dampDir = "/damp"
	}
	configClient := internal.NewConfigClient(dampDir)

	mux := http.NewServeMux()

	// API routes
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleStatus(w, r, dockerClient, dbClient, pgClient, redisHost, configClient)
	})
	mux.HandleFunc("/api/containers", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleContainers(w, r, dockerClient)
	})
	mux.HandleFunc("/api/containers/", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleContainerAction(w, r, dockerClient)
	})
	mux.HandleFunc("/api/services/", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleServiceAction(w, r, configClient, dockerClient)
	})
	mux.HandleFunc("/api/databases", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleDatabases(w, r, dbClient, pgClient)
	})
	mux.HandleFunc("/api/databases/", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleDatabaseAction(w, r, dbClient, pgClient)
	})
	mux.HandleFunc("/api/redis", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleRedis(w, r, redisHost)
	})
	mux.HandleFunc("/api/home", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleHomeDir(w, r)
	})
	mux.HandleFunc("/api/browse", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleBrowse(w, r)
	})
	mux.HandleFunc("/api/templates", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleTemplates(w, r, configClient)
	})
	mux.HandleFunc("/api/detect-template", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleDetectTemplate(w, r)
	})
	mux.HandleFunc("/api/projects", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			internal.HandleCreateProject(w, r, configClient, dbClient)
			return
		}
		projects, err := configClient.ListProjectsFromCaddy(dockerClient)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(projects)
	})
	mux.HandleFunc("/api/projects/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			internal.HandleDeleteProject(w, r, configClient, dockerClient, dbClient)
			return
		}
		internal.HandleProjectAction(w, r, dockerClient, configClient)
	})
	mux.HandleFunc("/api/engine/", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleEngine(w, r, configClient)
	})
	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		internal.HandleSSEEvents(w, r, dockerClient)
	})

	// Serve embedded frontend
	webContent, _ := fs.Sub(webFS, "web")
	fileServer := http.FileServer(http.FS(webContent))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path != "/" && !strings.Contains(path, ".") && !strings.HasPrefix(path, "/api/") {
			r.URL.Path = "/"
		}
		fileServer.ServeHTTP(w, r)
	})

	handler := loggingMiddleware(securityMiddleware(recoveryMiddleware(mux)))

	bind := os.Getenv("DASHBOARD_BIND")
	if bind == "" {
		bind = "127.0.0.1"
	}
	// Note: WriteTimeout is intentionally 0 so long-lived SSE streams (/api/events
	// and container log streams) are not forcibly terminated every 15 seconds.
	server := &http.Server{
		Addr:              bind + ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		log.Printf("DAMP Dashboard running on http://%s:%s", bind, port)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Could not listen on %s: %v\n", port, err)
		}
	}()

	<-stop
	log.Println("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		log.Fatalf("Server forced to shutdown: %v", err)
	}

	log.Println("Server gracefully stopped")
}
