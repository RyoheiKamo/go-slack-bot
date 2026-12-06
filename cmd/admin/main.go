// admin は管理画面のユーザーを操作するコマンド。
//
//	admin create-user <email> [--name=表示名]   ユーザーを作る
//	admin list-users                           ユーザーの一覧
//	admin change-password <email>              パスワードを変える（ログイン中のセッションは切れる）
//	admin delete-user <email> [--yes]          ユーザーを消す（--yes で確認を省く）
//
// パスワードは画面に表示せずに 2 回入力する（端末でないときは標準入力から 1 行ずつ読む）。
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
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	"github.com/RyoheiKamo/go-slack-bot/internal/config"
	"github.com/RyoheiKamo/go-slack-bot/internal/database"
	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

const (
	minPasswordLength = 8
	usageText         = `usage:
  admin create-user <email> [--name=表示名]
  admin list-users
  admin change-password <email>
  admin delete-user <email> [--yes]`
)

// userStore は users テーブルの操作（テストでは差し替える）。
type userStore interface {
	FindByEmail(ctx context.Context, email string) (*repository.User, error)
	ExistsByEmail(ctx context.Context, email string) (bool, error)
	Create(ctx context.Context, name, email, passwordHash string, now time.Time) (int64, error)
	List(ctx context.Context) ([]repository.UserSummary, error)
	UpdatePassword(ctx context.Context, id int64, passwordHash string, now time.Time) error
	Delete(ctx context.Context, id int64) error
}

// cli はコマンドの入出力と依存をまとめたもの。
type cli struct {
	store  userStore
	in     *bufio.Reader
	out    io.Writer
	errOut io.Writer
	// readPassword はプロンプトを出してパスワードを 1 つ読む。
	readPassword func(prompt string) (string, error)
	now          func() time.Time
	// bcryptCost はパスワードハッシュの強さ（テストでは下げる）。
	bcryptCost int
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usageText)
	}

	// 引数の誤りは DB に接続する前に知らせる
	if _, ok := commands[args[0]]; !ok {
		return errors.New(usageText)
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

	in := bufio.NewReader(os.Stdin)

	c := &cli{
		store:      repository.NewUserRepository(db),
		in:         in,
		out:        os.Stdout,
		errOut:     os.Stderr,
		now:        func() time.Time { return time.Now().UTC() },
		bcryptCost: bcrypt.DefaultCost,
	}
	c.readPassword = func(prompt string) (string, error) { return readPassword(in, prompt) }

	return c.run(ctx, args)
}

var commands = map[string]func(c *cli, ctx context.Context, args []string) error{
	"create-user":     (*cli).createUser,
	"list-users":      (*cli).listUsers,
	"change-password": (*cli).changePassword,
	"delete-user":     (*cli).deleteUser,
}

func (c *cli) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usageText)
	}

	cmd, ok := commands[args[0]]
	if !ok {
		return errors.New(usageText)
	}

	return cmd(c, ctx, args[1:])
}

func (c *cli) createUser(ctx context.Context, args []string) error {
	var name string

	email, err := parseArgs("create-user", args, func(fs *flag.FlagSet) {
		fs.StringVar(&name, "name", "", "表示名（省略時はメールアドレスの @ より前）")
	})
	if err != nil {
		return err
	}

	if name = strings.TrimSpace(name); name == "" {
		name, _, _ = strings.Cut(email, "@")
	}

	if !isEmail(email) {
		return errors.New("メールアドレスの形式が正しくありません。")
	}

	exists, err := c.store.ExistsByEmail(ctx, email)
	if err != nil {
		return err
	}

	if exists {
		return errors.New("このメールアドレスはすでに登録されています。")
	}

	hash, err := c.askNewPassword()
	if err != nil {
		return err
	}

	if _, err := c.store.Create(ctx, name, email, hash, c.now()); err != nil {
		return err
	}

	fmt.Fprintf(c.out, "管理ユーザーを作成しました: %s\n", email)

	return nil
}

func (c *cli) listUsers(ctx context.Context, args []string) error {
	if len(args) > 0 {
		return errors.New(usageText)
	}

	users, err := c.store.List(ctx)
	if err != nil {
		return err
	}

	if len(users) == 0 {
		fmt.Fprintln(c.out, "管理ユーザーはいません。admin create-user <email> で作成してください。")

		return nil
	}

	tw := tabwriter.NewWriter(c.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tEMAIL\tCREATED_AT (UTC)")

	for _, u := range users {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", u.ID, u.Name, u.Email, u.CreatedAt.UTC().Format("2006-01-02 15:04:05"))
	}

	return tw.Flush()
}

func (c *cli) changePassword(ctx context.Context, args []string) error {
	email, err := parseArgs("change-password", args, nil)
	if err != nil {
		return err
	}

	user, err := c.findUser(ctx, email)
	if err != nil {
		return err
	}

	hash, err := c.askNewPassword()
	if err != nil {
		return err
	}

	if err := c.store.UpdatePassword(ctx, user.ID, hash, c.now()); err != nil {
		return err
	}

	fmt.Fprintf(c.out, "パスワードを変更しました: %s（ログイン中のブラウザは次の操作でログイン画面に戻ります）\n", user.Email)

	return nil
}

func (c *cli) deleteUser(ctx context.Context, args []string) error {
	var yes bool

	email, err := parseArgs("delete-user", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&yes, "yes", false, "確認せずに削除する")
	})
	if err != nil {
		return err
	}

	user, err := c.findUser(ctx, email)
	if err != nil {
		return err
	}

	users, err := c.store.List(ctx)
	if err != nil {
		return err
	}

	if len(users) == 1 {
		fmt.Fprintln(c.errOut, "注意：最後の管理ユーザーです。削除すると、admin create-user で作り直すまで誰もログインできません。")
	}

	if !yes {
		fmt.Fprintf(c.errOut, "管理ユーザー %s（ID %d）を削除します。よろしいですか？ [y/N]: ", user.Email, user.ID)

		answer, err := c.in.ReadString('\n')
		if err != nil && !(errors.Is(err, io.EOF) && answer != "") {
			return errors.New("削除を中止しました。")
		}

		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "y", "yes":
		default:
			return errors.New("削除を中止しました。")
		}
	}

	if err := c.store.Delete(ctx, user.ID); err != nil {
		return err
	}

	fmt.Fprintf(c.out, "管理ユーザーを削除しました: %s（ログイン中のブラウザは次の操作でログイン画面に戻ります）\n", user.Email)

	return nil
}

func (c *cli) findUser(ctx context.Context, email string) (*repository.User, error) {
	user, err := c.store.FindByEmail(ctx, email)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, fmt.Errorf("管理ユーザーが見つかりません: %s", email)
	}

	return user, err
}

// askNewPassword は新しいパスワードを 2 回入力させ、bcrypt のハッシュを返す。
func (c *cli) askNewPassword() (string, error) {
	password, err := c.readPassword("パスワード（8文字以上）: ")
	if err != nil {
		return "", err
	}

	confirmation, err := c.readPassword("パスワード（確認）: ")
	if err != nil {
		return "", err
	}

	if errs := validatePassword(password, confirmation); len(errs) > 0 {
		return "", errors.New(strings.Join(errs, "\n"))
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), c.bcryptCost)
	if err != nil {
		return "", err
	}

	return string(hash), nil
}

// parseArgs は「<email> [--フラグ]」を読む（順番は問わない）。
func parseArgs(name string, args []string, setup func(fs *flag.FlagSet)) (string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	if setup != nil {
		setup(fs)
	}

	var positional []string

	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return "", errors.New(usageText)
		}

		if fs.NArg() == 0 {
			break
		}

		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}

	if len(positional) != 1 {
		return "", errors.New(usageText)
	}

	return strings.TrimSpace(positional[0]), nil
}

func isEmail(s string) bool {
	addr, err := mail.ParseAddress(s)

	return err == nil && addr.Address == s
}

func validatePassword(password, confirmation string) []string {
	var errs []string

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
