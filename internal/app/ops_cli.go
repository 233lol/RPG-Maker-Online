package app

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/webassets"
	"strings"
	"time"
	"unicode/utf8"
)

// parseOpsCommon splits common persistent flags from subcommand arguments so
// CLI commands can inherit the server's env/TOML configuration and override
// data dir / database URL explicitly.
func parseOpsCommon(args []string) (Config, []string, error) {
	var cfgPath, dataDir, dbURL string
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-data", "--data":
			if i+1 >= len(args) {
				return Config{}, nil, errors.New("-data requires a value")
			}
			i++
			dataDir = args[i]
		case "-database-url", "--database-url":
			if i+1 >= len(args) {
				return Config{}, nil, errors.New("-database-url requires a value")
			}
			i++
			dbURL = args[i]
		case "-config", "--config":
			if i+1 >= len(args) {
				return Config{}, nil, errors.New("-config requires a value")
			}
			i++
			cfgPath = args[i]
		default:
			rest = append(rest, a)
		}
	}
	var cfgArgs []string
	if cfgPath != "" {
		cfgArgs = append(cfgArgs, "-config", cfgPath)
	}
	cfg, err := config.LoadConfigArgs(cfgArgs)
	if err != nil {
		return Config{}, nil, err
	}
	if dataDir != "" {
		cfg.DataDir = dataDir
	}
	if dbURL != "" {
		cfg.DatabaseURL = dbURL
	}
	return cfg, rest, nil
}

func openOpsStore(cfg Config) (*Store, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	return OpenStoreWithOptions(cfg.DataDir, cfg.DatabaseURL, StoreOptions{ReadConns: cfg.DBReadConns, WriteConns: cfg.DBWriteConns})
}

func cliPasswordFlag(args []string, flags map[string]*string, valueFlags map[string]*int64) ([]string, error) {
	positional := []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		matched := false
		for name, dst := range flags {
			if a == "-"+name || a == "--"+name {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("-%s requires a value", name)
				}
				i++
				*dst = args[i]
				matched = true
				break
			}
			if strings.HasPrefix(a, "-"+name+"=") || strings.HasPrefix(a, "--"+name+"=") {
				*dst = a[strings.IndexByte(a, '=')+1:]
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		for name, dst := range valueFlags {
			if a == "-"+name || a == "--"+name {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("-%s requires a value", name)
				}
				i++
				var v int64
				if _, err := fmt.Sscanf(args[i], "%d", &v); err != nil {
					return nil, fmt.Errorf("-%s requires a number", name)
				}
				*dst = v
				matched = true
				break
			}
			if strings.HasPrefix(a, "-"+name+"=") || strings.HasPrefix(a, "--"+name+"=") {
				var v int64
				if _, err := fmt.Sscanf(a[strings.IndexByte(a, '=')+1:], "%d", &v); err != nil {
					return nil, fmt.Errorf("-%s requires a number", name)
				}
				*dst = v
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if strings.HasPrefix(a, "-") {
			return nil, fmt.Errorf("unknown flag %s", a)
		}
		positional = append(positional, a)
	}
	return positional, nil
}

func cliReadPassword(password, prompt string) (string, error) {
	if password != "" {
		return password, nil
	}
	if env := strings.TrimSpace(os.Getenv("RMO_CLI_PASSWORD")); env != "" {
		return env, nil
	}
	fmt.Fprint(os.Stderr, prompt)
	r := bufio.NewReader(os.Stdin)
	line, err := r.ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("password is required (use -password or RMO_CLI_PASSWORD)")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func cliValidatePassword(cfg Config, pw string) error {
	n := utf8.RuneCountInString(pw)
	if n == 0 {
		return errors.New("password cannot be empty")
	}
	if cfg.PasswordMinLength > 0 && n < cfg.PasswordMinLength {
		return fmt.Errorf("password must be at least %d characters", cfg.PasswordMinLength)
	}
	if n > maxPasswordRunes {
		return fmt.Errorf("password is too long (max %d)", maxPasswordRunes)
	}
	return nil
}

func runUserCLI(args []string) int {
	cfg, rest, err := parseOpsCommon(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 2
	}
	if len(rest) == 0 || rest[0] == "help" || rest[0] == "-h" || rest[0] == "--help" {
		fmt.Fprintln(os.Stderr, `Usage:
  rmo user list [common flags]
  rmo user create <username> [-password <pw>] [-role admin|user] [-quota-mb N]
  rmo user passwd <username> [-password <pw>]
  rmo user disable|enable <username>
  rmo user delete <username>

Common flags: -data <dir>, -database-url <url>, -config <rmo.toml>
Environment: RMO_DATA_DIR, RMO_DATABASE_URL, RMO_CONFIG, RMO_CLI_PASSWORD`)
		return 0
	}
	cmd := rest[0]
	cmdArgs := rest[1:]
	password := ""
	role := "user"
	var quotaMB int64
	switch cmd {
	case "list":
		positional, err := cliPasswordFlag(cmdArgs, map[string]*string{}, map[string]*int64{})
		if err != nil || len(positional) > 0 {
			if err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
			} else {
				fmt.Fprintln(os.Stderr, "error: user list takes no arguments")
			}
			return 2
		}
		store, err := openOpsStore(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		defer store.Close()
		users, err := store.ListUsers()
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		fmt.Printf("%-6s %-24s %-6s %-8s %-10s %-20s\n", "ID", "USERNAME", "ROLE", "DISABLED", "QUOTA_MB", "CREATED")
		for _, u := range users {
			quota := "-"
			if u.QuotaBytes > 0 {
				quota = fmt.Sprintf("%d", u.QuotaBytes>>20)
			}
			fmt.Printf("%-6d %-24s %-6s %-8t %-10s %-20s\n", u.ID, u.Username, u.Role, u.Disabled, quota, time.Unix(u.CreatedAt, 0).Format("2006-01-02 15:04"))
		}
		return 0

	case "create", "passwd", "disable", "enable", "delete":
		valueFlags := map[string]*string{"password": &password, "role": &role}
		numFlags := map[string]*int64{"quota-mb": &quotaMB}
		positional, err := cliPasswordFlag(cmdArgs, valueFlags, numFlags)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 2
		}
		if len(positional) != 1 {
			fmt.Fprintln(os.Stderr, "error: username is required")
			return 2
		}
		username := positional[0]
		store, err := openOpsStore(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		defer store.Close()
		switch cmd {
		case "create":
			if !validUsername(username) {
				fmt.Fprintln(os.Stderr, "error: username must be 3-32 chars of letters, digits, _ - .")
				return 2
			}
			if role != "admin" && role != "user" {
				fmt.Fprintln(os.Stderr, "error: role must be admin or user")
				return 2
			}
			if _, err := store.GetUserByUsername(username); err == nil {
				fmt.Fprintf(os.Stderr, "error: user %q already exists\n", username)
				return 1
			}
			pw, err := cliReadPassword(password, "Password: ")
			if err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 2
			}
			if err := cliValidatePassword(cfg, pw); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 2
			}
			hash, err := hashPassword(pw)
			if err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			u, err := store.CreateUser(username, hash, role)
			if err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			if quotaMB > 0 {
				if err := store.UpdateUserQuota(u.ID, quotaMB<<20); err != nil {
					fmt.Fprintln(os.Stderr, "error:", err)
					return 1
				}
			}
			fmt.Printf("created user %s (id %d, role %s)\n", u.Username, u.ID, u.Role)
			return 0
		case "passwd":
			u, err := store.GetUserByUsername(username)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: user %q not found\n", username)
				return 1
			}
			pw, err := cliReadPassword(password, "New password: ")
			if err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 2
			}
			if err := cliValidatePassword(cfg, pw); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 2
			}
			hash, err := hashPassword(pw)
			if err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			if err := store.UpdateUserPassword(u.ID, hash); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			_ = store.DeleteSessionsByUser(u.ID)
			store.DeleteLoginChallengesByUser(u.ID)
			store.DeleteRuntimeSessionsByUser(u.ID)
			_ = store.DeleteLaunchTicketsByUser(u.ID)
			fmt.Printf("password updated for %s; sessions revoked\n", u.Username)
			return 0
		case "disable", "enable":
			u, err := store.GetUserByUsername(username)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: user %q not found\n", username)
				return 1
			}
			disabled := cmd == "disable"
			if err := store.UpdateUser(u.ID, u.Role, disabled, ""); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			if disabled {
				_ = store.DeleteSessionsByUser(u.ID)
				store.DeleteLoginChallengesByUser(u.ID)
				store.DeleteRuntimeSessionsByUser(u.ID)
				_ = store.DeleteLaunchTicketsByUser(u.ID)
			}
			fmt.Printf("user %s disabled=%t\n", u.Username, disabled)
			return 0
		case "delete":
			u, err := store.GetUserByUsername(username)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: user %q not found\n", username)
				return 1
			}
			users, err := store.ListUsers()
			if err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			if u.Role == "admin" {
				admins := 0
				for _, x := range users {
					if x.Role == "admin" && !x.Disabled {
						admins++
					}
				}
				if admins <= 1 {
					fmt.Fprintln(os.Stderr, "error: refusing to delete the last active administrator")
					return 1
				}
			}
			if err := store.DeleteUser(u.ID); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			fmt.Printf("deleted user %s\n", u.Username)
			return 0
		}
	}
	fmt.Fprintf(os.Stderr, "error: unknown user command %q\n", cmd)
	return 2
}

func opsBackupDir(cfg Config) string {
	if cfg.BackupDir != "" {
		return cfg.BackupDir
	}
	return filepath.Join(cfg.DataDir, "backups")
}

func runBackupCLI(args []string) int {
	cfg, rest, err := parseOpsCommon(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 2
	}
	var outPath string
	force := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "-force" || a == "--force" {
			force = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			fmt.Fprintf(os.Stderr, "error: unknown flag %s\n", a)
			return 2
		}
		if outPath != "" {
			fmt.Fprintln(os.Stderr, "error: backup takes at most one output path")
			return 2
		}
		outPath = a
	}
	store, err := openOpsStore(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer store.Close()
	if outPath == "" {
		dir := opsBackupDir(cfg)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		ext := ".db"
		if strings.TrimSpace(cfg.BackupEncryptionKey) != "" {
			ext += ".enc"
		}
		outPath = filepath.Join(dir, "rmo-manual-"+time.Now().Format(autoBackupLayout)+ext)
	}
	if _, err := os.Stat(outPath); err == nil && !force {
		fmt.Fprintf(os.Stderr, "error: %s already exists (use -force to overwrite)\n", outPath)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	tmp := outPath + ".tmp"
	_ = os.Remove(tmp)
	if err := store.BackupTo(tmp); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintln(os.Stderr, "error: backup failed:", err)
		return 1
	}
	if err := verifySQLiteBackup(tmp); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintln(os.Stderr, "error: backup validation failed:", err)
		return 1
	}
	if strings.TrimSpace(cfg.BackupEncryptionKey) != "" {
		if !strings.HasSuffix(outPath, ".enc") {
			outPath += ".enc"
		}
		encTmp := tmp + ".enc"
		_ = os.Remove(encTmp)
		if _, err := encryptBackupCLI(tmp, encTmp, cfg.BackupEncryptionKey); err != nil {
			_ = os.Remove(tmp)
			_ = os.Remove(encTmp)
			fmt.Fprintln(os.Stderr, "error: encrypt backup:", err)
			return 1
		}
		_ = os.Remove(tmp)
		tmp = encTmp
	}
	_ = os.Remove(outPath)
	if err := os.Rename(tmp, outPath); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	fmt.Println(outPath)
	return 0
}

func runRestoreCLI(args []string) int {
	cfg, rest, err := parseOpsCommon(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 2
	}
	var inPath string
	yes := false
	for _, a := range rest {
		switch a {
		case "-yes", "--yes", "-y":
			yes = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			fmt.Fprintf(os.Stderr, "error: unknown flag %s\n", a)
			return 2
		}
		if inPath != "" {
			fmt.Fprintln(os.Stderr, "error: restore takes one backup path")
			return 2
		}
		inPath = a
	}
	if inPath == "" {
		fmt.Fprintln(os.Stderr, "Usage: rmo restore <backup.db|backup.db.enc> [-yes] [common flags]")
		return 2
	}
	if !yes {
		fmt.Fprintf(os.Stderr, "This will replace all data in %s from %s.\nType 'yes' to continue: ", cfg.DataDir, inPath)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			fmt.Fprintln(os.Stderr, "aborted")
			return 1
		}
	}
	// Validate/decrypt/migrate a copy before touching the live database.
	verifier := &App{cfg: cfg}
	check := verifier.VerifyBackupFile(inPath)
	if !check.OK {
		fmt.Fprintln(os.Stderr, "error: backup validation failed:", check.Error)
		return 1
	}
	workDir, err := os.MkdirTemp("", "rmo-cli-restore-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer os.RemoveAll(workDir)
	staged := filepath.Join(workDir, "rmo.db")
	encrypted, err := isEncryptedBackupPathCLI(inPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if encrypted {
		if _, err := decryptBackupCLI(inPath, staged, cfg.BackupEncryptionKey); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else if err := copyFileSimpleCLI(inPath, staged); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	tmpStore, err := OpenStore(workDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	_ = tmpStore.Close()
	store, err := openOpsStore(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer store.Close()
	if err := store.RestoreFromFile(staged); err != nil {
		fmt.Fprintln(os.Stderr, "error: restore failed:", err)
		return 1
	}
	_ = store.ClearAllAuthSessions()
	fmt.Println("restore completed; all users must sign in again")
	return 0
}

type doctorReport struct {
	Version  string            `json:"version"`
	Checks   []doctorCheckItem `json:"checks"`
	OK       bool              `json:"ok"`
	Warnings int               `json:"warnings"`
	Failures int               `json:"failures"`
}

type doctorCheckItem struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail
	Detail string `json:"detail"`
}

func runDoctorCLI(args []string) int {
	cfg, rest, err := parseOpsCommon(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 2
	}
	jsonOut := false
	for _, a := range rest {
		switch a {
		case "-json", "--json":
			jsonOut = true
		default:
			fmt.Fprintf(os.Stderr, "error: unknown argument %s\n", a)
			return 2
		}
	}
	rep := doctorReport{Version: currentBuildInfo().Version}
	add := func(name, status, detail string) {
		rep.Checks = append(rep.Checks, doctorCheckItem{Name: name, Status: status, Detail: detail})
		if status == "warn" {
			rep.Warnings++
		} else if status == "fail" {
			rep.Failures++
		}
	}
	if webassets.HasRuntimeBundles() {
		add("runtime assets", "ok", "embedded runtime and worker bundles present")
	} else {
		add("runtime assets", "fail", "embedded runtime bundles missing; rebuild with pnpm run build")
	}
	if st, err := os.Stat(cfg.DataDir); err != nil || !st.IsDir() {
		add("data directory", "warn", fmt.Sprintf("%s does not exist yet (created on first start)", cfg.DataDir))
	} else {
		probe := filepath.Join(cfg.DataDir, ".rmo-doctor-probe")
		if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
			add("data directory", "fail", fmt.Sprintf("%s is not writable: %v", cfg.DataDir, err))
		} else {
			_ = os.Remove(probe)
			add("data directory", "ok", cfg.DataDir)
		}
	}
	dbExists := true
	if strings.TrimSpace(cfg.DatabaseURL) == "" {
		dbPath := filepath.Join(cfg.DataDir, "rmo.db")
		if _, err := os.Stat(dbPath); err != nil {
			dbExists = false
			add("database", "warn", fmt.Sprintf("SQLite database %s does not exist yet (will be initialized on first start)", dbPath))
		}
	}
	if dbExists {
		store, err := OpenStoreWithOptions(cfg.DataDir, cfg.DatabaseURL, StoreOptions{ReadConns: cfg.DBReadConns, WriteConns: cfg.DBWriteConns})
		if err != nil {
			add("database", "fail", err.Error())
		} else {
			users, uerr := store.CountUsers()
			games, gerr := store.ListGames(true)
			_ = store.Close()
			if uerr != nil || gerr != nil {
				add("database", "fail", fmt.Sprintf("read failed: %v / %v", uerr, gerr))
			} else {
				driver := "sqlite"
				if strings.HasPrefix(strings.ToLower(cfg.DatabaseURL), "postgres") {
					driver = "postgres"
				}
				add("database", "ok", fmt.Sprintf("%s connected (%d users, %d games)", driver, users, len(games)))
			}
		}
	}
	for _, root := range cfg.LibraryRoots {
		if st, err := os.Stat(root); err == nil && st.IsDir() {
			add("library root", "ok", root)
		} else {
			add("library root", "warn", fmt.Sprintf("%s is not an accessible directory", root))
		}
	}
	backupDir := opsBackupDir(cfg)
	if backups, err := listAutoBackups(backupDir); err != nil {
		add("backups", "warn", fmt.Sprintf("cannot read backup directory %s: %v", backupDir, err))
	} else if len(backups) == 0 {
		add("backups", "warn", fmt.Sprintf("no automatic backups found in %s", backupDir))
	} else {
		add("backups", "ok", fmt.Sprintf("%d automatic backup(s) in %s (latest %s)", len(backups), backupDir, filepath.Base(backups[len(backups)-1].path)))
	}
	if cfg.BackupHours > 0 && strings.TrimSpace(cfg.BackupEncryptionKey) == "" {
		add("backup encryption", "warn", "backup encryption is disabled")
	} else if cfg.BackupHours > 0 {
		add("backup encryption", "ok", "enabled")
	}
	if strings.TrimSpace(cfg.SaveEncryptionKey) != "" {
		add("save encryption", "ok", "enabled")
	} else {
		add("save encryption", "warn", "save blobs are stored in plaintext (set -save-encryption-key to encrypt)")
	}
	if len(cfg.SaveEncryptionOldKeys) > 0 {
		add("save key rotation", "warn", "old save encryption keys are still configured; remove them after rotation completes")
	}
	rep.OK = rep.Failures == 0
	if jsonOut {
		data, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(data))
	} else {
		fmt.Printf("RPG Maker Online %s\n", rep.Version)
		for _, c := range rep.Checks {
			mark := "OK"
			if c.Status == "warn" {
				mark = "WARN"
			} else if c.Status == "fail" {
				mark = "FAIL"
			}
			fmt.Printf("[%-4s] %-18s %s\n", mark, c.Name, c.Detail)
		}
		fmt.Printf("%d warning(s), %d failure(s)\n", rep.Warnings, rep.Failures)
	}
	if rep.OK {
		return 0
	}
	return 1
}
