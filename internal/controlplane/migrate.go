package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sistematlan/damp/internal/host"
	"github.com/sistematlan/damp/internal/native"
	"github.com/sistematlan/damp/internal/runtimes"
)

// MigrationOptions configures the v0.8/v0.9 Docker -> v1.0 Hybrid Native migration.
type MigrationOptions struct {
	MigrateDatabases bool `json:"migrate_databases"`
	RetireContainers bool `json:"retire_containers"`
	PruneImages      bool `json:"prune_images"`
	AutoStartDocker  bool `json:"auto_start_docker"`
}

// MigrationBannerStatus tells the Control Panel UI whether to offer the 1-click
// v0.9 -> v1.0 migration assistant.
type MigrationBannerStatus struct {
	ShowBanner       bool     `json:"show_banner"`
	Completed        bool     `json:"completed"`
	Dismissed        bool     `json:"dismissed"`
	DockerRunning    bool     `json:"docker_running"`
	HasDockerMySQL   bool     `json:"has_docker_mysql"`
	LegacyContainers []string `json:"legacy_containers,omitempty"`
	LastBackupDir    string   `json:"last_backup_dir,omitempty"`
}

// MigrationReport summarizes every action performed by `damp migrate` / `POST /api/migrate`.
type MigrationReport struct {
	CompletedAt       string   `json:"completed_at"`
	Dismissed         bool     `json:"dismissed,omitempty"`
	BackupDir         string   `json:"backup_dir,omitempty"`
	DumpedDatabases   []string `json:"dumped_databases,omitempty"`
	ImportedDatabases []string `json:"imported_databases,omitempty"`
	RetiredContainers []string `json:"retired_containers,omitempty"`
	PrunedImages      []string `json:"pruned_images,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
	Summary           string   `json:"summary"`
}

func (c *ConfigClient) migrationStatePath() string {
	return filepath.Join(c.runtimeRootDir(), "migration_v1.json")
}

func (c *ConfigClient) loadMigrationReport() (MigrationReport, bool) {
	raw, err := os.ReadFile(c.migrationStatePath())
	if err != nil {
		return MigrationReport{}, false
	}
	var rep MigrationReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return MigrationReport{}, false
	}
	return rep, true
}

func (c *ConfigClient) saveMigrationReport(rep MigrationReport) error {
	if err := os.MkdirAll(filepath.Dir(c.migrationStatePath()), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.migrationStatePath(), raw, 0o644)
}

// DismissMigrationBanner records that the user dismissed the v0.9 migration prompt.
func (c *ConfigClient) DismissMigrationBanner() error {
	rep, _ := c.loadMigrationReport()
	rep.Dismissed = true
	return c.saveMigrationReport(rep)
}

// EvaluateMigrationBanner checks in <1ms (zero subprocesses) whether existing
// legacy Docker containers or pre-v1.0 repo projects suggest offering `damp migrate`.
func (c *ConfigClient) EvaluateMigrationBanner(dockerRunning bool, dockerCtrs []ContainerInfo, projects []ProjectStatus) MigrationBannerStatus {
	rep, exists := c.loadMigrationReport()
	st := MigrationBannerStatus{
		Completed:     exists && rep.CompletedAt != "",
		Dismissed:     exists && rep.Dismissed,
		DockerRunning: dockerRunning,
		LastBackupDir: rep.BackupDir,
	}
	if st.Completed || st.Dismissed {
		return st
	}

	nativeProjects := make(map[string]bool)
	hasInRepoCompose := false
	for _, p := range projects {
		if p.ExecutionMode == "native" {
			nativeProjects[p.Name] = true
		}
		if p.RuntimeMode == "repo" && p.Path != "" {
			hasInRepoCompose = true
		}
	}

	if dockerRunning {
		for _, ctr := range dockerCtrs {
			if ctr.Name == "damp-db" {
				st.HasDockerMySQL = true
				st.LegacyContainers = append(st.LegacyContainers, ctr.Name)
				continue
			}
			if ctr.Name == "damp-caddy" || ctr.Name == "damp-dashboard" {
				st.LegacyContainers = append(st.LegacyContainers, ctr.Name)
				continue
			}
			if !ctr.IsDamp {
				for pName := range nativeProjects {
					if containerMatchesProject(ctr, pName) {
						st.LegacyContainers = append(st.LegacyContainers, ctr.Name)
						break
					}
				}
			}
		}
		if len(st.LegacyContainers) > 0 {
			st.ShowBanner = true
		}
		return st
	}

	// Docker is currently stopped: if the user has pre-existing v0.8/v0.9 projects
	// with in-repo docker-compose.yml files, offer the non-intrusive migration assistant.
	if hasInRepoCompose && len(projects) > 0 {
		st.ShowBanner = true
	}
	return st
}

// RunLegacyMigration safely rescues MySQL databases from Docker `damp-db` into
// `~/.damp/backups/v1-migration-<ts>/`, imports them into Native Host MySQL,
// retires obsolete v0.8/v0.9 Docker containers (disabling auto-restart), and
// optionally prunes old per-project Docker images.
func (c *ConfigClient) RunLegacyMigration(ctx context.Context, dc *DockerClient, opts MigrationOptions, logFn func(string)) (*MigrationReport, error) {
	emit := func(msg string) {
		if logFn != nil {
			logFn(msg)
		}
	}

	rep := &MigrationReport{
		CompletedAt: time.Now().UTC().Format(time.RFC3339),
	}

	c.LoadEnvIntoProcess()
	bind := normalizeLoopbackHost(os.Getenv("DAMP_BIND"))
	dbPort := firstNonEmpty(os.Getenv("DB_PORT"), "3306")
	dbPortInt := 3306
	_, _ = fmt.Sscanf(dbPort, "%d", &dbPortInt)
	dockerRootPass := firstNonEmpty(os.Getenv("DB_ROOT_PASSWORD"), "root")

	// 1. Connect to Docker (auto-starting OrbStack / Docker Desktop if requested & installed)
	dockerAlive := dc != nil && dc.Ping(ctx) == nil
	if !dockerAlive && opts.AutoStartDocker && dc != nil {
		emit("Docker is stopped; launching Docker daemon temporarily to inspect v0.9 volumes...")
		if provider, err := host.StartDockerDaemon(); err == nil {
			dc.ResetOfflineCache()
			emit("Waiting for " + provider + " socket...")
			for i := 0; i < 24; i++ {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(1500 * time.Millisecond):
				}
				dc.ResetOfflineCache()
				if dc.Ping(ctx) == nil {
					dockerAlive = true
					break
				}
			}
		}
	}

	if !dockerAlive {
		rep.Summary = "Docker daemon is not active; registered projects are already configured for ⚡ Zero-Docker Native mode."
		_ = c.saveMigrationReport(*rep)
		return rep, nil
	}

	allCtrs, err := dc.ListContainers(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("list docker containers: %w", err)
	}

	ctrByName := make(map[string]ContainerInfo)
	for _, ctr := range allCtrs {
		ctrByName[ctr.Name] = ctr
	}

	// 2. Rescue & Migrate MySQL Databases from Docker `damp-db` -> Native Host MySQL
	if opts.MigrateDatabases {
		if dbCtr, hasDampDB := ctrByName["damp-db"]; hasDampDB {
			emit("Found legacy Docker MySQL container (damp-db). Preparing zero-loss SQL backup...")
			wasHostMySQLUp := ! (dbCtr.State == "running") && native.IsTCPListening(bind, dbPortInt)

			// Avoid port 3306 bind collision if Native Host MySQL is already occupying :3306 while damp-db is stopped
			if dbCtr.State != "running" && wasHostMySQLUp {
				emit("Pausing Native Host MySQL briefly so Docker damp-db can mount port " + dbPort + "...")
				_ = c.nativeSup.ControlHostDB("mysql", "stop")
			}

			if dbCtr.State != "running" {
				if sErr := dc.StartContainer(ctx, "damp-db"); sErr != nil {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("Could not start damp-db container: %v", sErr))
				}
			}

			// Wait up to 22s for mysqld inside damp-db to accept queries
			dampDBReady := false
			activeDockerPass := dockerRootPass
			for attempt := 0; attempt < 22; attempt++ {
				if ok, usedPass := pingDockerMySQL("damp-db", activeDockerPass); ok {
					dampDBReady = true
					activeDockerPass = usedPass
					break
				}
				time.Sleep(1 * time.Second)
			}

			var dumpedFiles []struct {
				dbName string
				path   string
			}

			if dampDBReady {
				userDBs, lErr := listDockerMySQLDatabases("damp-db", activeDockerPass)
				if lErr != nil {
					rep.Warnings = append(rep.Warnings, "Could not list databases in damp-db: "+lErr.Error())
				} else if len(userDBs) > 0 {
					backupDir := filepath.Join(c.runtimeRootDir(), "backups", "v1-migration-"+time.Now().Format("20060102-150405"))
					if mkErr := os.MkdirAll(backupDir, 0o755); mkErr != nil {
						return nil, fmt.Errorf("create backup dir: %w", mkErr)
					}
					rep.BackupDir = backupDir

					for _, dbName := range userDBs {
						emit("Backing up Docker database '" + dbName + "'...")
						sqlBytes, dErr := dumpDockerMySQLDatabase("damp-db", activeDockerPass, dbName)
						if dErr != nil {
							rep.Warnings = append(rep.Warnings, fmt.Sprintf("Dump %s failed: %v", dbName, dErr))
							continue
						}
						sqlFile := filepath.Join(backupDir, dbName+".sql")
						if wErr := os.WriteFile(sqlFile, sqlBytes, 0o644); wErr != nil {
							rep.Warnings = append(rep.Warnings, fmt.Sprintf("Save %s.sql failed: %v", dbName, wErr))
							continue
						}
						rep.DumpedDatabases = append(rep.DumpedDatabases, dbName)
						dumpedFiles = append(dumpedFiles, struct{ dbName, path string }{dbName, sqlFile})
					}
				} else {
					emit("No user databases found inside Docker damp-db.")
				}
			} else {
				rep.Warnings = append(rep.Warnings, "Docker damp-db did not become ready in time; its volume was left untouched.")
			}

			// Park damp-db cleanly & disable restart=unless-stopped so it never fights port 3306 again
			emit("Parking Docker damp-db (keeping volume intact as safety net, restart=no)...")
			_ = exec.CommandContext(ctx, "docker", "update", "--restart=no", "damp-db").Run()
			_ = dc.StopContainer(ctx, "damp-db")

			// Start Native Host MySQL and import all rescued databases!
			hasNativeMySQL := false
			for _, rt := range c.runtimeMgr.Discover() {
				if rt.Kind == runtimes.KindMySQL && rt.Installed {
					hasNativeMySQL = true
					break
				}
			}

			if len(dumpedFiles) > 0 {
				if hasNativeMySQL || wasHostMySQLUp || native.IsTCPListening(bind, dbPortInt) {
					if !native.IsTCPListening(bind, dbPortInt) {
						emit("Starting Native Host MySQL on :" + dbPort + "...")
						if mErr := c.nativeSup.ControlHostDB("mysql", "start"); mErr != nil {
							rep.Warnings = append(rep.Warnings, fmt.Sprintf("Could not auto-start Native MySQL (%v); your .sql backups are safe in %s", mErr, rep.BackupDir))
						}
					}
					if native.IsTCPListening(bind, dbPortInt) {
						hostDB := NewDatabaseClient(bind, dbPort, dockerRootPass)
						for _, item := range dumpedFiles {
							emit("Importing '" + item.dbName + "' into Native Host MySQL...")
							if impErr := hostDB.ImportDatabase(item.dbName, item.path); impErr != nil {
								rep.Warnings = append(rep.Warnings, fmt.Sprintf("Import %s into Native MySQL: %v (backup safe at %s)", item.dbName, impErr, item.path))
								continue
							}
							rep.ImportedDatabases = append(rep.ImportedDatabases, item.dbName)
						}
					}
				} else {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("Native Host MySQL is not installed yet (`brew install mysql@8.4`); all %d database(s) were safely backed up to %s", len(dumpedFiles), rep.BackupDir))
				}
			} else if wasHostMySQLUp && !native.IsTCPListening(bind, dbPortInt) {
				_ = c.nativeSup.ControlHostDB("mysql", "start")
			}
		}
	}

	// 3. Retire Legacy Containers for Core & Native-Mode Projects
	if opts.RetireContainers {
		projects, _ := c.ListProjectsWithContainers(allCtrs)
		nativeProjs := make(map[string]bool)
		for _, p := range projects {
			if p.ExecutionMode == "native" {
				nativeProjs[p.Name] = true
			}
		}
		_, hasNativeWeb := c.runtimeMgr.PrimaryWebServer()
		hasNativeMailpit := false
		for _, rt := range c.runtimeMgr.Discover() {
			if rt.Kind == runtimes.KindMailpit && rt.Installed {
				hasNativeMailpit = true
			}
		}

		for _, ctr := range allCtrs {
			switch {
			case ctr.Name == "damp-dashboard":
				_ = exec.CommandContext(ctx, "docker", "rm", "-f", ctr.Name).Run()
				rep.RetiredContainers = append(rep.RetiredContainers, ctr.Name)

			case ctr.Name == "damp-caddy" && hasNativeWeb:
				_ = exec.CommandContext(ctx, "docker", "rm", "-f", ctr.Name).Run()
				rep.RetiredContainers = append(rep.RetiredContainers, ctr.Name)

			case ctr.Name == "damp-mailpit" && hasNativeMailpit:
				_ = exec.CommandContext(ctx, "docker", "rm", "-f", ctr.Name).Run()
				rep.RetiredContainers = append(rep.RetiredContainers, ctr.Name)

			case ctr.Name == "damp-db" || ctr.Name == "damp-postgres" || ctr.Name == "damp-redis":
				// Never delete DB containers/volumes! Just disable auto-restart and stop them.
				_ = exec.CommandContext(ctx, "docker", "update", "--restart=no", ctr.Name).Run()
				if ctr.State == "running" {
					_ = dc.StopContainer(ctx, ctr.Name)
				}
				rep.RetiredContainers = append(rep.RetiredContainers, ctr.Name+" (parked, volume preserved)")

			case !ctr.IsDamp:
				for pName := range nativeProjs {
					if containerMatchesProject(ctr, pName) {
						emit("Retiring legacy project container '" + ctr.Name + "' (now ⚡ Native)...")
						_ = exec.CommandContext(ctx, "docker", "rm", "-f", ctr.Name).Run()
						rep.RetiredContainers = append(rep.RetiredContainers, ctr.Name)
						break
					}
				}
			}
		}

		// 4. Optional: Prune old custom-built per-project Docker images
		if opts.PruneImages {
			for pName := range nativeProjs {
				for _, imgCand := range []string{pName + "-app:latest", pName + "_app:latest", pName + ":latest"} {
					if out, err := exec.CommandContext(ctx, "docker", "image", "rm", imgCand).CombinedOutput(); err == nil && len(out) > 0 {
						rep.PrunedImages = append(rep.PrunedImages, imgCand)
					}
				}
			}
			_ = exec.CommandContext(ctx, "docker", "image", "prune", "-f").Run()
		}
	}

	// Build concise human summary
	var parts []string
	if len(rep.ImportedDatabases) > 0 {
		parts = append(parts, fmt.Sprintf("%d DB(s) migrated to Native MySQL", len(rep.ImportedDatabases)))
	} else if len(rep.DumpedDatabases) > 0 {
		parts = append(parts, fmt.Sprintf("%d DB(s) backed up to %s", len(rep.DumpedDatabases), rep.BackupDir))
	}
	if len(rep.RetiredContainers) > 0 {
		parts = append(parts, fmt.Sprintf("%d legacy container(s) retired", len(rep.RetiredContainers)))
	}
	if len(rep.PrunedImages) > 0 {
		parts = append(parts, fmt.Sprintf("%d project image(s) removed", len(rep.PrunedImages)))
	}
	if len(parts) == 0 {
		rep.Summary = "Migration check complete — no legacy Docker databases or containers needed cleanup."
	} else {
		rep.Summary = strings.Join(parts, " · ")
	}

	_ = c.saveMigrationReport(*rep)
	_ = c.SyncNativeWeb(dc, c.nativeSup.IsRunning("native-web"))
	return rep, nil
}

func pingDockerMySQL(containerName, rootPass string) (bool, string) {
	for _, pass := range []string{rootPass, ""} {
		cmd := exec.Command("docker", "exec", "damp-db", "mysqladmin", "ping", "-h", "127.0.0.1", "-uroot")
		if containerName != "" {
			cmd = exec.Command("docker", "exec", containerName, "mysqladmin", "ping", "-h", "127.0.0.1", "-uroot")
		}
		if pass != "" {
			cmd.Env = append(os.Environ(), "MYSQL_PWD="+pass)
		}
		if err := cmd.Run(); err == nil {
			return true, pass
		}
	}
	return false, rootPass
}

func listDockerMySQLDatabases(containerName, rootPass string) ([]string, error) {
	args := []string{"exec"}
	if rootPass != "" {
		args = append(args, "-e", "MYSQL_PWD="+rootPass)
	}
	args = append(args, containerName, "mysql", "-uroot", "-N", "-e", "SHOW DATABASES")
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%v (%s)", err, strings.TrimSpace(string(out)))
	}
	var dbs []string
	for _, ln := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(ln)
		if name == "" || systemDBs[name] || !validDBName.MatchString(name) {
			continue
		}
		dbs = append(dbs, name)
	}
	return dbs, nil
}

func dumpDockerMySQLDatabase(containerName, rootPass, dbName string) ([]byte, error) {
	args := []string{"exec"}
	if rootPass != "" {
		args = append(args, "-e", "MYSQL_PWD="+rootPass)
	}
	args = append(args, containerName, "mysqldump", "-uroot", "--single-transaction", "--routines", "--triggers", dbName)
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%v (%s)", err, strings.TrimSpace(string(out)))
	}
	return out, nil
}
