package backup

import (
	"github.com/blagojsk/machinator/internal/model"
)

// The exact argv per engine, and nothing else. Every one of these is a
// program and its arguments as separate values -- there is no shell here and
// no string a caller supplied is ever concatenated into one, which is why a
// database name and a container name are refused by their patterns before any
// of this is built.
//
// The password is never an argument. It is in a file named by --env-file, which
// docker reads when it creates the exec or the container, and redis-cli reads
// it from REDISCLI_AUTH. An empty envFile means the command needs none.

// envFlag is the argument pair that gives docker an env-file, or nothing.
func envFlag(envFile string) []string {
	if envFile == "" {
		return nil
	}
	return []string{"--env-file", envFile}
}

// clientEnv is the environment a command run inside the database's container needs: the password under the name the
// engine's own client reads.
func clientEnv(spec model.BackupSpec) []string {
	switch spec.Engine {
	case model.EnginePostgreSQL:
		return []string{"PGPASSWORD=" + spec.Password}
	case model.EngineMySQL, model.EngineMariaDB:
		return []string{"MYSQL_PWD=" + spec.Password}
	case model.EngineRedis:
		return []string{"REDISCLI_AUTH=" + spec.Password}
	default:
		return nil
	}
}

// readyEnv is clientEnv for the readiness probe, which PostgreSQL's needs no password for.
func readyEnv(spec model.BackupSpec) []string {
	if spec.Engine == model.EnginePostgreSQL {
		return nil
	}
	return clientEnv(spec)
}

// scratchEnv is the environment a scratch container starts with.
func scratchEnv(spec model.BackupSpec) []string {
	switch spec.Engine {
	case model.EnginePostgreSQL:
		return []string{"POSTGRES_PASSWORD=" + spec.Password, "POSTGRES_USER=" + spec.Name, "POSTGRES_DB=" + spec.Name}
	case model.EngineMySQL:
		return []string{"MYSQL_ROOT_PASSWORD=" + spec.Password, "MYSQL_DATABASE=" + spec.Name}
	case model.EngineMariaDB:
		return []string{"MARIADB_ROOT_PASSWORD=" + spec.Password, "MARIADB_DATABASE=" + spec.Name}
	case model.EngineRedis:
		return []string{model.RedisPasswordVariable + "=" + spec.Password}
	default:
		return nil
	}
}

// execArgs is the start of every `docker exec`: its flags, the env-file and the container.
func execArgs(container, envFile string, flags ...string) []string {
	args := append([]string{"exec"}, flags...)
	args = append(args, envFlag(envFile)...)
	return append(args, container)
}

// dumpCommand writes one engine's dump to standard output.
//
//	postgresql  pg_dump --format=custom  -- compressed and pg_restore's own input
//	mysql       mysqldump --single-transaction  -- one consistent snapshot, no lock
//	mariadb     mariadb-dump --single-transaction  -- the same, under MariaDB's own program name
//	redis       redis-cli --rdb -  -- the snapshot file itself, on standard output
func dumpCommand(spec model.BackupSpec, container, envFile string) (string, []string) {
	args := execArgs(container, envFile)
	switch spec.Engine {
	case model.EnginePostgreSQL:
		return "docker", append(args, "pg_dump", "--format=custom", "--no-owner",
			"--username", spec.Name, "--dbname", spec.Name)
	case model.EngineMySQL:
		return "docker", append(args, "mysqldump", "--single-transaction", "--user", mysqlUser, "--databases", spec.Name)
	case model.EngineMariaDB:
		return "docker", append(args, "mariadb-dump", "--single-transaction", "--user", mysqlUser, "--databases", spec.Name)
	case model.EngineRedis:
		return "docker", append(args, "redis-cli", "--no-auth-warning", "--rdb", "-")
	default:
		return "", nil
	}
}

// restoreCommand reads one engine's dump from standard input. Redis has none:
// its snapshot is a file the server loads at start, not a stream a client can
// replay, so it is restored by copying the file in -- see restoreInto.
func restoreCommand(spec model.BackupSpec, container, envFile string) (string, []string) {
	args := execArgs(container, envFile, "-i")
	switch spec.Engine {
	case model.EnginePostgreSQL:
		return "docker", append(args, "pg_restore", "--clean", "--if-exists", "--no-owner",
			"--username", spec.Name, "--dbname", spec.Name)
	case model.EngineMySQL:
		return "docker", append(args, "mysql", "--user", mysqlUser)
	case model.EngineMariaDB:
		return "docker", append(args, "mariadb", "--user", mysqlUser)
	default:
		return "", nil
	}
}

// readyCommand asks whether the engine is accepting connections yet. It is
// polled, so it has to fail rather than block. MySQL and MariaDB are asked with a
// query over TCP: the image's temporary init server listens on a socket only
// (--skip-networking) and runs before root has a password, and `ping` exits 0
// even when it is refused, so neither can pass for the real server.
func readyCommand(spec model.BackupSpec, container, envFile string) (string, []string) {
	args := execArgs(container, envFile)
	switch spec.Engine {
	case model.EnginePostgreSQL:
		return "docker", append(args, "pg_isready", "--username", spec.Name, "--dbname", spec.Name)
	case model.EngineMySQL:
		return "docker", append(args, "mysql", "--user", mysqlUser, "--protocol", "tcp", "--host", "127.0.0.1",
			"--execute", "SELECT 1")
	case model.EngineMariaDB:
		return "docker", append(args, "mariadb", "--user", mysqlUser, "--protocol", "tcp", "--host", "127.0.0.1",
			"--execute", "SELECT 1")
	case model.EngineRedis:
		return "docker", append(args, "redis-cli", "--no-auth-warning", "PING")
	default:
		return "", nil
	}
}

// checkCommand is what a restored copy has to answer for the restore to count
// as verified: not "is the process up", which readyCommand already asked, but
// a read of what the dump was supposed to put there.
func checkCommand(spec model.BackupSpec, container, envFile string) (string, []string) {
	args := execArgs(container, envFile)
	switch spec.Engine {
	case model.EnginePostgreSQL:
		return "docker", append(args, "psql", "--username", spec.Name, "--dbname", spec.Name,
			"--tuples-only", "--no-align", "--command", "SELECT count(*) FROM pg_tables")
	case model.EngineMySQL:
		return "docker", append(args, "mysql", "--user", mysqlUser, "--database", spec.Name, "--execute", "SHOW TABLES")
	case model.EngineMariaDB:
		return "docker", append(args, "mariadb", "--user", mysqlUser, "--database", spec.Name, "--execute", "SHOW TABLES")
	case model.EngineRedis:
		return "docker", append(args, "redis-cli", "--no-auth-warning", "DBSIZE")
	default:
		return "", nil
	}
}

// createCommand brings up the scratch container a restore is verified in: the
// same engine at the same version, with the same credential, and nothing
// published -- it answers on the Docker network and is removed either way.
//
// Redis is created rather than run: its data has to be in place before the
// server starts, because starting is when it reads the snapshot.
func createCommand(spec model.BackupSpec, scratch, envFile string) (string, []string) {
	image := spec.Engine.Image(spec.Version)
	switch spec.Engine {
	case model.EnginePostgreSQL, model.EngineMySQL, model.EngineMariaDB:
		return "docker", append([]string{"run", "--detach", "--name", scratch}, append(envFlag(envFile), image)...)
	case model.EngineRedis:
		args := append([]string{"create", "--name", scratch}, envFlag(envFile)...)
		return "docker", append(args, image, "sh", "-c", model.RedisStartScript())
	default:
		return "", nil
	}
}

// saveOffCommand stops Redis writing its own snapshot. It runs before a
// restore replaces that snapshot, because the restart that follows begins
// with a shutdown, and a shutdown with save points configured writes the data
// being replaced straight back over the file.
func saveOffCommand(spec model.BackupSpec, container, envFile string) (string, []string) {
	return "docker", append(execArgs(container, envFile), "redis-cli", "--no-auth-warning", "CONFIG", "SET", "save", "")
}

// saveCommand has Redis write its snapshot to its volume now.
func saveCommand(spec model.BackupSpec, container, envFile string) (string, []string) {
	return "docker", append(execArgs(container, envFile), "redis-cli", "--no-auth-warning", "SAVE")
}

// mysqlUser is who a dump and a restore connect to MySQL and MariaDB as. The database is
// created by the image from MYSQL_ROOT_PASSWORD, so root is the account that
// exists and the one a restore of a whole database needs.
const mysqlUser = "root"
