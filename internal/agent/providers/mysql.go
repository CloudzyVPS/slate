package providers

import (
	"fmt"
	"log"
	"os/exec"
	"strings"

	"slate/internal/config"
)

// MySQL manages MariaDB/MySQL databases and users via the local root socket
// (Ubuntu's MariaDB authenticates root over the unix socket, so no password is
// needed when running as root).
type MySQL struct{ dev bool }

// NewMySQL builds the MySQL provider.
func NewMySQL(cfg config.Config) *MySQL { return &MySQL{dev: cfg.Dev} }

// CreateDatabase creates a database and a user granted on it. name and user must
// already be validated to [A-Za-z0-9_]; password is random alphanumeric — so no
// value here can break out of the SQL string.
func (m *MySQL) CreateDatabase(name, user, password string) error {
	sql := fmt.Sprintf(
		"CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;\n"+
			"CREATE USER IF NOT EXISTS '%s'@'localhost' IDENTIFIED BY '%s';\n"+
			"ALTER USER '%s'@'localhost' IDENTIFIED BY '%s';\n"+
			"GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'localhost';\n"+
			"FLUSH PRIVILEGES;\n",
		name, user, password, user, password, name, user)
	return m.run(sql)
}

// DropDatabase removes a database and its user.
func (m *MySQL) DropDatabase(name, user string) error {
	sql := fmt.Sprintf(
		"DROP DATABASE IF EXISTS `%s`;\nDROP USER IF EXISTS '%s'@'localhost';\nFLUSH PRIVILEGES;\n",
		name, user)
	return m.run(sql)
}

func (m *MySQL) run(sql string) error {
	if m.dev {
		log.Printf("[dev] would run mysql: %s", strings.ReplaceAll(strings.TrimSpace(sql), "\n", " "))
		return nil
	}
	cmd := exec.Command("mysql")
	cmd.Stdin = strings.NewReader(sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("mysql: %v: %s", err, out)
	}
	return nil
}
