// admin は管理画面のユーザーを操作するコマンド。
//
//	admin create-user <email> [--name=表示名]
//
// パスワードは画面に表示せずに 2 回入力する（端末でないときは標準入力から 2 行読む）。
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/database"
	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

const minPasswordLength = 8

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() error {
	return errors.New("usage: admin create-user <email> [--name=表示名]")
}

func run(args []string) error {
	if len(args) == 0 || args[0] != "create-user" {
		return usage()
	}

	email, name, err := parseCreateUserArgs(args[1:])
	if err != nil {
		return err
	}

	in := bufio.NewReader(os.Stdin)

	password, err := readPassword(in, "パスワード（8文字以上）: ")
	if err != nil {
		return err
	}

	confirmation, err := readPassword(in, "パスワード（確認）: ")
	if err != nil {
		return err
	}

	if errs := validate(email, password, confirmation); len(errs) > 0 {
		return errors.New(strings.Join(errs, "\n"))
	}

	cfg, err := config.Load(0)
	if err != nil {
		return err
	}

	ctx := context.Background()

	db, err := database.Open(ctx, cfg.DB.DSN(false))
	if err != nil {
		return err
	}
	defer db.Close()

	users := repository.NewUserRepository(db)

	exists, err := users.ExistsByEmail(ctx, email)
	if err != nil {
		return err
	}

	if exists {
		return errors.New("このメールアドレスはすでに登録されています。")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	if _, err := users.Create(ctx, name, email, string(hash), time.Now().UTC()); err != nil {
		return err
	}

	fmt.Printf("管理ユーザーを作成しました: %s\n", email)

	return nil
}

// parseCreateUserArgs は「<email> [--name=…]」を読む（順番は問わない）。
func parseCreateUserArgs(args []string) (email, name string, err error) {
	fs := flag.NewFlagSet("create-user", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	namePtr := fs.String("name", "", "表示名（省略時はメールアドレスの @ より前）")

	var positional []string

	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return "", "", usage()
		}

		if fs.NArg() == 0 {
			break
		}

		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}

	if len(positional) != 1 {
		return "", "", usage()
	}

	email = strings.TrimSpace(positional[0])
	name = strings.TrimSpace(*namePtr)

	if name == "" {
		name, _, _ = strings.Cut(email, "@")
		if name == "" {
			name = email
		}
	}

	return email, name, nil
}

func validate(email, password, confirmation string) []string {
	var errs []string

	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
		errs = append(errs, "メールアドレスの形式が正しくありません。")
	}

	if utf8.RuneCountInString(password) < minPasswordLength {
		errs = append(errs, fmt.Sprintf("パスワードは%d文字以上で入力してください。", minPasswordLength))
	}

	if password != confirmation {
		errs = append(errs, "パスワードと確認用パスワードが一致しません。")
	}

	return errs
}

func readPassword(in *bufio.Reader, prompt string) (string, error) {
	fd := int(os.Stdin.Fd())

	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, prompt)

		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)

		if err != nil {
			return "", err
		}

		return string(b), nil
	}

	line, err := in.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", errors.New("パスワードを標準入力から読めませんでした。")
	}

	return strings.TrimRight(line, "\r\n"), nil
}
