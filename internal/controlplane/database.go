package controlplane

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
)

var validDBName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

type DatabaseClient struct {
	host     string
	port     string
	dsn      string
	password string
}

type PostgresClient struct {
	host     string
	port     string
	dsn      string
	password string
}

func normalizeLoopbackHost(bind string) string {
	b := strings.TrimSpace(bind)
	if b == "" || b == "0.0.0.0" || b == "::" {
		return "127.0.0.1"
	}
	return b
}

func buildMySQLDSN(host, port, password string) string {
	return fmt.Sprintf("root:%s@tcp(%s)/?timeout=2s&readTimeout=2s&writeTimeout=2s", password, net.JoinHostPort(host, port))
}

func NewDatabaseClient(host, port, password string) *DatabaseClient {
	h := normalizeLoopbackHost(host)
	p := strings.TrimSpace(port)
	if p == "" {
		p = "3306"
	}
	return &DatabaseClient{
		host:     h,
		port:     p,
		dsn:      buildMySQLDSN(h, p, password),
		password: password,
	}
}

func NewPostgresClient(host, port, password string) *PostgresClient {
	h := normalizeLoopbackHost(host)
	p := strings.TrimSpace(port)
	if p == "" {
		p = "5432"
	}
	return &PostgresClient{
		host:     h,
		port:     p,
		dsn:      fmt.Sprintf("host=%s port=%s user=root password=%s dbname=postgres sslmode=disable connect_timeout=2", h, p, password),
		password: password,
	}
}

// connect opens a MySQL connection, automatically falling back to an empty root
// password on loopback (`127.0.0.1`) when Homebrew Native MySQL uses blank root auth.
func (d *DatabaseClient) connect(ctx context.Context) (*sql.DB, string, error) {
	db, err := sql.Open("mysql", d.dsn)
	if err != nil {
		return nil, d.password, err
	}
	pingErr := db.PingContext(ctx)
	if pingErr == nil {
		return db, d.password, nil
	}
	_ = db.Close()

	if d.password != "" && (d.host == "127.0.0.1" || d.host == "localhost") && strings.Contains(pingErr.Error(), "Error 1045") {
		altDB, altErr := sql.Open("mysql", buildMySQLDSN(d.host, d.port, ""))
		if altErr == nil {
			if altPing := altDB.PingContext(ctx); altPing == nil {
				d.password = ""
				d.dsn = buildMySQLDSN(d.host, d.port, "")
				return altDB, "", nil
			}
			_ = altDB.Close()
		}
	}
	return nil, d.password, pingErr
}

var systemDBs = map[string]bool{
	"information_schema": true,
	"mysql":              true,
	"performance_schema": true,
	"sys":                true,
}

var systemPGDBs = map[string]bool{
	"postgres":  true,
	"template0": true,
	"template1": true,
}

// ── MySQL ─────────────────────────────────────────────────

func (d *DatabaseClient) ListDatabases() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return d.ListDatabasesContext(ctx)
}

func (d *DatabaseClient) ListDatabasesContext(ctx context.Context) ([]string, error) {
	db, _, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, "SHOW DATABASES")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	databases := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		if !systemDBs[name] {
			databases = append(databases, name)
		}
	}
	return databases, nil
}

func (d *DatabaseClient) CreateDatabase(name string) error {
	if !validDBName.MatchString(name) {
		return fmt.Errorf("invalid database name")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, _, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()

	_, err = db.ExecContext(ctx, fmt.Sprintf(
		"CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci",
		name,
	))
	return err
}

func (d *DatabaseClient) DropDatabase(name string) error {
	if !validDBName.MatchString(name) {
		return fmt.Errorf("invalid database name")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, _, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()

	_, err = db.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", name))
	return err
}

func findHostBinary(names []string, extraPaths []string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil && p != "" {
			return p
		}
	}
	for _, p := range extraPaths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func (d *DatabaseClient) DumpBytes(name string) ([]byte, error) {
	if !validDBName.MatchString(name) {
		return nil, fmt.Errorf("invalid database name")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	if db, activePass, err := d.connect(ctx); err == nil {
		_ = db.Close()
		d.password = activePass
	}
	cancel()

	// 1. Prefer native host mysqldump / mariadb-dump directly over TCP (Zero-Docker!)
	dumpBin := findHostBinary(
		[]string{"mysqldump", "mariadb-dump"},
		[]string{
			"/opt/homebrew/opt/mysql@8.4/bin/mysqldump",
			"/opt/homebrew/opt/mysql@8.0/bin/mysqldump",
			"/opt/homebrew/opt/mysql/bin/mysqldump",
			"/opt/homebrew/bin/mysqldump",
			"/usr/local/opt/mysql@8.4/bin/mysqldump",
			"/usr/local/opt/mysql@8.0/bin/mysqldump",
			"/usr/local/opt/mysql/bin/mysqldump",
			"/usr/local/bin/mysqldump",
		},
	)
	if dumpBin != "" {
		cmd := exec.Command(dumpBin,
			"--protocol=TCP",
			"-h", d.host,
			"-P", d.port,
			"-uroot",
			"--single-transaction",
			"--routines",
			"--triggers",
			name,
		)
		if d.password != "" {
			cmd.Env = append(os.Environ(), "MYSQL_PWD="+d.password)
		}
		if output, err := cmd.CombinedOutput(); err == nil {
			return output, nil
		}
	}

	// 2. Fallback to Docker container mysqldump
	cmd := exec.Command("docker", "exec", "-e", "MYSQL_PWD="+d.password, "damp-db", "mysqldump",
		"-uroot",
		"--single-transaction",
		"--routines",
		"--triggers",
		name)

	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("mysqldump failed: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

func (d *DatabaseClient) DumpDatabase(name string, outputPath string) error {
	output, err := d.DumpBytes(name)
	if err != nil {
		return err
	}
	if err := os.WriteFile(outputPath, output, 0o644); err != nil {
		return fmt.Errorf("failed to write dump file: %w", err)
	}
	return nil
}

func (d *DatabaseClient) ImportDatabase(name, sqlFilePath string) error {
	if !validDBName.MatchString(name) {
		return fmt.Errorf("invalid database name")
	}
	f, err := os.Open(sqlFilePath)
	if err != nil {
		return err
	}
	defer f.Close()

	_ = d.CreateDatabase(name)
	mysqlBin := findHostBinary(
		[]string{"mysql", "mariadb"},
		[]string{
			"/opt/homebrew/opt/mysql@8.4/bin/mysql",
			"/opt/homebrew/opt/mysql@8.0/bin/mysql",
			"/opt/homebrew/opt/mysql/bin/mysql",
			"/opt/homebrew/bin/mysql",
			"/usr/local/opt/mysql@8.4/bin/mysql",
			"/usr/local/opt/mysql@8.0/bin/mysql",
			"/usr/local/opt/mysql/bin/mysql",
			"/usr/local/bin/mysql",
		},
	)
	if mysqlBin != "" {
		cmd := exec.Command(mysqlBin, "--protocol=TCP", "-h", d.host, "-P", d.port, "-uroot", name)
		if d.password != "" {
			cmd.Env = append(os.Environ(), "MYSQL_PWD="+d.password)
		}
		cmd.Stdin = f
		if out, err := cmd.CombinedOutput(); err == nil {
			return nil
		} else if _, seekErr := f.Seek(0, 0); seekErr != nil {
			return fmt.Errorf("mysql import failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
	}

	cmd := exec.Command("docker", "exec", "-i", "-e", "MYSQL_PWD="+d.password, "damp-db", "mysql", "-uroot", name)
	cmd.Stdin = f
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("mysql import failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ── PostgreSQL (via TCP) ──────────────────────────────────

func (p *PostgresClient) connectMaintenance() (*sql.DB, error) {
	return sql.Open("postgres", p.dsn)
}

func (p *PostgresClient) ListDatabases() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return p.ListDatabasesContext(ctx)
}

func (p *PostgresClient) ListDatabasesContext(ctx context.Context) ([]string, error) {
	db, err := p.connectMaintenance()
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, "SELECT datname FROM pg_database WHERE datistemplate = false ORDER BY datname")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	databases := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		if !systemPGDBs[name] {
			databases = append(databases, name)
		}
	}
	return databases, nil
}

func (p *PostgresClient) CreateDatabase(name string) error {
	if !validDBName.MatchString(name) {
		return fmt.Errorf("invalid database name")
	}
	db, err := p.connectMaintenance()
	if err != nil {
		return err
	}
	defer db.Close()

	_, err = db.Exec(fmt.Sprintf("CREATE DATABASE \"%s\"", name))
	return err
}

func (p *PostgresClient) DropDatabase(name string) error {
	if !validDBName.MatchString(name) {
		return fmt.Errorf("invalid database name")
	}
	db, err := p.connectMaintenance()
	if err != nil {
		return err
	}
	defer db.Close()

	_, err = db.Exec(fmt.Sprintf("DROP DATABASE IF EXISTS \"%s\"", name))
	return err
}

func (p *PostgresClient) DumpBytes(name string) ([]byte, error) {
	if !validDBName.MatchString(name) {
		return nil, fmt.Errorf("invalid database name")
	}
	pgDumpBin := findHostBinary(
		[]string{"pg_dump"},
		[]string{
			"/opt/homebrew/opt/postgresql@17/bin/pg_dump",
			"/opt/homebrew/opt/postgresql@16/bin/pg_dump",
			"/opt/homebrew/opt/postgresql@15/bin/pg_dump",
			"/opt/homebrew/bin/pg_dump",
			"/usr/local/opt/postgresql@16/bin/pg_dump",
			"/usr/local/bin/pg_dump",
		},
	)
	if pgDumpBin != "" {
		cmd := exec.Command(pgDumpBin, "-h", p.host, "-p", p.port, "-U", "root", name)
		cmd.Env = append(os.Environ(), "PGPASSWORD="+p.password)
		if output, err := cmd.CombinedOutput(); err == nil {
			return output, nil
		}
	}

	cmd := exec.Command("docker", "exec", "-e", "PGPASSWORD="+p.password, "damp-postgres", "pg_dump", "-U", "root", name)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("pg_dump failed: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

// ── Redis (via TCP) ───────────────────────────────────────

type RedisInfo struct {
	Connected bool   `json:"connected"`
	Version   string `json:"version"`
	Keys      string `json:"keys"`
	Memory    string `json:"memory"`
}

func GetRedisInfo(host, port string) RedisInfo {
	h := normalizeLoopbackHost(host)
	p := strings.TrimSpace(port)
	if p == "" {
		p = "6379"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(h, p), 600*time.Millisecond)
	if err != nil {
		return RedisInfo{Connected: false}
	}
	defer conn.Close()

	info := RedisInfo{Connected: true}

	_ = conn.SetDeadline(time.Now().Add(600 * time.Millisecond))
	fmt.Fprintf(conn, "*2\r\n$4\r\nINFO\r\n$3\r\nall\r\n")

	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "redis_version:") {
			info.Version = strings.TrimSpace(strings.TrimPrefix(line, "redis_version:"))
		}
		if strings.HasPrefix(line, "used_memory_human:") {
			info.Memory = strings.TrimSpace(strings.TrimPrefix(line, "used_memory_human:"))
		}
		if strings.HasPrefix(line, "db0:keys=") {
			info.Keys = strings.TrimSpace(line)
		}
		if line == "" && info.Version != "" && info.Memory != "" {
			break
		}
	}

	return info
}

// ── HTTP Handlers ─────────────────────────────────────────

func HandleDatabases(w http.ResponseWriter, r *http.Request, dc *DatabaseClient, pg *PostgresClient) {
	engine := r.URL.Query().Get("engine")

	switch r.Method {
	case http.MethodGet:
		if engine == "postgres" {
			dbs, err := pg.ListDatabases()
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "authentication") || strings.Contains(strings.ToLower(err.Error()), "password") {
					jsonError(w, "PostgreSQL auth mismatch (check DB_ROOT_PASSWORD in ~/.damp/core/.env): "+err.Error(), http.StatusServiceUnavailable)
					return
				}
				jsonError(w, "PostgreSQL is offline. Start it from Overview first.", http.StatusServiceUnavailable)
				return
			}
			jsonResponse(w, dbs)
			return
		}
		dbs, err := dc.ListDatabases()
		if err != nil {
			if strings.Contains(err.Error(), "Error 1045") || strings.Contains(strings.ToLower(err.Error()), "access denied") {
				jsonError(w, "MySQL is running, but root password differs from DB_ROOT_PASSWORD in .env", http.StatusServiceUnavailable)
				return
			}
			jsonError(w, "MySQL is offline. Start it from Overview first.", http.StatusServiceUnavailable)
			return
		}
		jsonResponse(w, dbs)

	case http.MethodPost:
		var body struct {
			Name   string `json:"name"`
			Engine string `json:"engine"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			jsonError(w, "Database name is required", http.StatusBadRequest)
			return
		}
		if !validDBName.MatchString(body.Name) {
			jsonError(w, "Invalid database name: use letters, numbers, underscores and hyphens only", http.StatusBadRequest)
			return
		}
		if body.Engine == "postgres" {
			if err := pg.CreateDatabase(body.Name); err != nil {
				jsonError(w, "Could not create PostgreSQL database (is PostgreSQL running?): "+err.Error(), http.StatusServiceUnavailable)
				return
			}
		} else {
			if err := dc.CreateDatabase(body.Name); err != nil {
				jsonError(w, "Could not create MySQL database (is MySQL running?): "+err.Error(), http.StatusServiceUnavailable)
				return
			}
		}
		jsonResponse(w, map[string]string{"status": "created", "name": body.Name, "engine": body.Engine})

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func HandleDatabaseAction(w http.ResponseWriter, r *http.Request, dc *DatabaseClient, pg *PostgresClient) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/databases/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) == 0 || parts[0] == "" || !validDBName.MatchString(parts[0]) {
		jsonError(w, "Invalid database name", http.StatusBadRequest)
		return
	}
	name := parts[0]
	engine := r.URL.Query().Get("engine")

	if len(parts) == 2 && parts[1] == "export" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		var dump []byte
		var err error
		if engine == "postgres" {
			dump, err = pg.DumpBytes(name)
		} else {
			dump, err = dc.DumpBytes(name)
		}
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		filename := fmt.Sprintf("%s_%s.sql", name, time.Now().Format("20060102_150405"))
		if r.Method == http.MethodPost {
			home, _ := os.UserHomeDir()
			destDir := filepath.Join(home, "Downloads")
			if st, err := os.Stat(destDir); err != nil || !st.IsDir() {
				destDir = filepath.Join(home, ".damp", "exports")
				_ = os.MkdirAll(destDir, 0o755)
			}
			destPath := filepath.Join(destDir, filename)
			if err := os.WriteFile(destPath, dump, 0o644); err != nil {
				jsonError(w, fmt.Sprintf("write SQL export: %v", err), http.StatusInternalServerError)
				return
			}
			jsonResponse(w, map[string]interface{}{
				"status":   "exported",
				"filename": filename,
				"path":     destPath,
				"dir":      destDir,
				"bytes":    len(dump),
			})
			return
		}
		w.Header().Set("Content-Type", "application/sql; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		_, _ = w.Write(dump)
		return
	}

	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if engine == "postgres" {
		if err := pg.DropDatabase(name); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		if err := dc.DropDatabase(name); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	jsonResponse(w, map[string]string{"status": "dropped", "name": name})
}

func HandleRedis(w http.ResponseWriter, r *http.Request, host, port string) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	jsonResponse(w, GetRedisInfo(host, port))
}
