package appstore

import (
	"errors"
	"slices"
	"strings"

	"finallyshell/internal/monitor"
	"finallyshell/internal/remotefs"
)

// ComposeLine builds additional Compose subcommands using the same project
// validation, working directory and argument quoting as the Docker tab.
func ComposeLine(cli monitor.ComposeCLI, project monitor.Compose, args ...string) (string, error) {
	if err := monitor.CheckComposeProject(project); err != nil {
		return "", err
	}
	base := []string{"-p", project.Project}
	for _, file := range project.Files {
		base = append(base, "-f", file)
	}
	base = append(base, args...)
	var line string
	switch cli.Flavor {
	case monitor.ComposeV2:
		line = cli.Engine.Line(append([]string{"compose"}, base...)...)
	case monitor.ComposeV1, monitor.ComposePodman:
		line = string(cli.Flavor) + " " + ShellArgs(base...)
		if cli.Engine.Sudo {
			line = "sudo -n " + line
		}
	default:
		return "", errors.New("Compose unavailable")
	}
	return "cd " + remotefs.ShellQuote(project.Dir) + " && " + line, nil
}

func ShellArgs(args ...string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, remotefs.ShellQuote(arg))
	}
	return strings.Join(quoted, " ")
}

// DataOwnerCommand maps application data owners through rootless Podman's
// user namespace. For a system engine the caller supplies root access.
func DataOwnerCommand(engine monitor.DockerCmd) (command string, root bool) {
	if engine.Tool == "podman" && !engine.Root && !engine.Sudo {
		return engine.Line("unshare", "chown"), false
	}
	return "chown", true
}

func ExecLine(cli monitor.ComposeCLI, project monitor.Compose, service string, args ...string) (string, error) {
	if !monitor.ValidName(service) || len(args) == 0 || slices.ContainsFunc(args, func(arg string) bool { return strings.ContainsRune(arg, 0) }) {
		return "", errors.New("invalid application service command")
	}
	return ComposeLine(cli, project, append([]string{"exec", "-T", service}, args...)...)
}

// AdminLine reads the current password inside the database container.
// The SQL stream remains on stdin all the way into the database client.
func AdminLine(cli monitor.ComposeCLI, project monitor.Compose, app *App) (string, error) {
	db := app.DatabaseInfo()
	if db == nil || !keyPattern.MatchString(db.Password) || db.User != "" && !keyPattern.MatchString(db.User) {
		return "", errors.New("database administrator is unavailable")
	}
	secret := `"${` + db.Password + `:?}"`
	var script string
	switch app.DatabaseKind() {
	case "mysql":
		script = `MYSQL_PWD=` + secret + ` exec mysql --batch -uroot`
	case "mariadb":
		script = `MYSQL_PWD=` + secret + ` exec mariadb --batch -uroot`
	case "postgres":
		user := "postgres"
		if db.User != "" {
			user = `"${` + db.User + `:-postgres}"`
		}
		script = `PGPASSWORD=` + secret + ` exec psql -X -v ON_ERROR_STOP=1 -h 127.0.0.1 -U ` + user + ` -d postgres`
	default:
		return "", errors.New("database administrator is unavailable")
	}
	return ExecLine(cli, project, db.Service, "sh", "-c", script)
}
