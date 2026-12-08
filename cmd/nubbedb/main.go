package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"golang.org/x/crypto/ssh/terminal"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
)

const usage = `usage: nubbedb [-config path] <action> [options...]

Edit the Nubbe database while nubbed is stopped. For password changes while
nubbed is running, use nubbectl or the web admin.

Commands:

  create-user [-admin] <username>  Create a new user
  change-password <username>       Change password for a user
  help                             Show this help message
`

func init() {
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), usage)
	}
}

func main() {
	var configPath string
	flag.StringVar(&configPath, "config", config.DefaultPath, "path to configuration file")
	flag.Parse()

	var cfg *config.Server
	if configPath != "" {
		var err error
		cfg, err = config.Load(configPath)
		if err != nil {
			log.Fatalf("failed to load config file: %v", err)
		}
	} else {
		cfg = config.Defaults()
	}

	db, err := database.Open(cfg.DB.Driver, cfg.DB.Source)
	if err != nil {
		log.Fatalf("failed to open database: %v", err)
	}

	ctx := context.Background()

	switch cmd := flag.Arg(0); cmd {
	case "create-user":
		// Accept flags before or after the username.
		fs := flag.NewFlagSet("", flag.ExitOnError)
		admin := fs.Bool("admin", false, "make the new user admin")
		fs.Parse(flag.Args()[1:])
		username := fs.Arg(0)
		if fs.NArg() > 0 {
			fs.Parse(fs.Args()[1:])
		}
		if username == "" || strings.HasPrefix(username, "-") || fs.NArg() > 0 {
			flag.Usage()
			os.Exit(1)
		}

		password, err := readPassword()
		if err != nil {
			log.Fatalf("failed to read password: %v", err)
		}

		user := database.NewUser(username)
		user.Admin = *admin
		if err := user.SetPassword(password); err != nil {
			log.Fatalf("failed to set user password: %v", err)
		}
		if err := db.StoreUser(ctx, user); err != nil {
			log.Fatalf("failed to create user: %v", err)
		}
	case "change-password":
		username := flag.Arg(1)
		if username == "" {
			flag.Usage()
			os.Exit(1)
		}

		user, err := db.GetUser(ctx, username)
		if err != nil {
			log.Fatalf("failed to get user: %v", err)
		}

		password, err := readPassword()
		if err != nil {
			log.Fatalf("failed to read password: %v", err)
		}

		if err := user.SetPassword(password); err != nil {
			log.Fatalf("failed to set user password: %v", err)
		}

		if err := db.UpdateUser(ctx, user.ID, database.UserUpdate{Password: &user.Password}); err != nil {
			log.Fatalf("failed to update password: %v", err)
		}
	default:
		flag.Usage()
		if cmd != "help" {
			os.Exit(1)
		}
	}
}

func readPassword() (string, error) {
	return readPasswordInput(os.Stdin, terminal.IsTerminal, terminal.ReadPassword)
}

func readPasswordInput(input *os.File, isTerminal func(int) bool, readTerminal func(int) ([]byte, error)) (string, error) {
	var password []byte
	var err error
	fd := int(input.Fd())

	if isTerminal(fd) {
		fmt.Printf("Password: ")
		password, err = readTerminal(fd)
		if err != nil {
			return "", err
		}
		fmt.Printf("\n")
	} else {
		fmt.Fprintf(os.Stderr, "Warning: Reading password from stdin.\n")
		// TODO: the buffering messes up repeated calls to readPassword
		scanner := bufio.NewScanner(input)
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return "", err
			}
			return "", io.ErrUnexpectedEOF
		}
		password = scanner.Bytes()

	}
	if len(password) == 0 {
		return "", fmt.Errorf("zero length password")
	}

	return string(password), nil
}
