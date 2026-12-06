package main

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/RyoheiKamo/go-slack-bot/internal/repository"
)

type fakeStore struct {
	users  []*repository.User
	nextID int64
}

func (f *fakeStore) FindByEmail(_ context.Context, email string) (*repository.User, error) {
	for _, u := range f.users {
		if strings.EqualFold(u.Email, email) {
			return u, nil
		}
	}

	return nil, repository.ErrNotFound
}

func (f *fakeStore) ExistsByEmail(ctx context.Context, email string) (bool, error) {
	_, err := f.FindByEmail(ctx, email)

	return err == nil, nil
}

func (f *fakeStore) Create(_ context.Context, name, email, hash string, _ time.Time) (int64, error) {
	f.nextID++
	f.users = append(f.users, &repository.User{ID: f.nextID, Name: name, Email: email, Password: hash})

	return f.nextID, nil
}

func (f *fakeStore) List(context.Context) ([]repository.UserSummary, error) {
	var list []repository.UserSummary
	for _, u := range f.users {
		list = append(list, repository.UserSummary{ID: u.ID, Name: u.Name, Email: u.Email})
	}

	return list, nil
}

func (f *fakeStore) UpdatePassword(_ context.Context, id int64, hash string, _ time.Time) error {
	for _, u := range f.users {
		if u.ID == id {
			u.Password = hash

			return nil
		}
	}

	return repository.ErrNotFound
}

func (f *fakeStore) Delete(_ context.Context, id int64) error {
	for i, u := range f.users {
		if u.ID == id {
			f.users = append(f.users[:i], f.users[i+1:]...)

			return nil
		}
	}

	return repository.ErrNotFound
}

// newTestCLI は passwords を順に入力し、stdin を確認の回答に使う CLI を作る。
func newTestCLI(store *fakeStore, stdin string, passwords ...string) (*cli, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer

	c := &cli{
		store:      store,
		in:         bufio.NewReader(strings.NewReader(stdin)),
		out:        &out,
		errOut:     &errOut,
		now:        time.Now,
		bcryptCost: bcrypt.MinCost,
	}
	c.readPassword = func(string) (string, error) {
		p := passwords[0]
		passwords = passwords[1:]

		return p, nil
	}

	return c, &out, &errOut
}

func passwordMatches(u *repository.User, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(password)) == nil
}

func TestCreateUser(t *testing.T) {
	store := &fakeStore{}
	c, out, _ := newTestCLI(store, "", "password123", "password123")

	if err := c.run(context.Background(), []string{"create-user", "--name=管理者", "admin@example.com"}); err != nil {
		t.Fatal(err)
	}

	if len(store.users) != 1 || store.users[0].Name != "管理者" || !passwordMatches(store.users[0], "password123") {
		t.Fatalf("users = %+v", store.users)
	}

	if !strings.Contains(out.String(), "作成しました") {
		t.Errorf("out = %q", out.String())
	}

	// 表示名を省略すると @ より前、登録済みのメールアドレスはエラー
	c, _, _ = newTestCLI(store, "", "password123", "password123")
	if err := c.run(context.Background(), []string{"create-user", "taro@example.com"}); err != nil || store.users[1].Name != "taro" {
		t.Fatalf("err = %v users = %+v", err, store.users)
	}

	c, _, _ = newTestCLI(store, "", "password123", "password123")
	if err := c.run(context.Background(), []string{"create-user", "admin@example.com"}); err == nil || !strings.Contains(err.Error(), "すでに登録") {
		t.Fatalf("duplicate err = %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	ctx := context.Background()
	store := &fakeStore{}

	c, _, _ := newTestCLI(store, "", "password123", "password123")
	if err := c.run(ctx, []string{"create-user", "admin@example.com"}); err != nil {
		t.Fatal(err)
	}

	// 短い・一致しないパスワードは変えない
	for _, pw := range [][2]string{{"short", "short"}, {"new-password-1", "new-password-2"}} {
		c, _, _ = newTestCLI(store, "", pw[0], pw[1])
		if err := c.run(ctx, []string{"change-password", "admin@example.com"}); err == nil {
			t.Fatalf("expected error for %v", pw)
		}

		if !passwordMatches(store.users[0], "password123") {
			t.Fatal("password must not change on validation error")
		}
	}

	c, out, _ := newTestCLI(store, "", "new-password-1", "new-password-1")
	if err := c.run(ctx, []string{"change-password", "Admin@Example.com"}); err != nil {
		t.Fatal(err)
	}

	if !passwordMatches(store.users[0], "new-password-1") || !strings.Contains(out.String(), "変更しました") {
		t.Fatalf("password not changed: %q", out.String())
	}

	c, _, _ = newTestCLI(store, "")
	if err := c.run(ctx, []string{"change-password", "nobody@example.com"}); err == nil || !strings.Contains(err.Error(), "見つかりません") {
		t.Fatalf("missing user err = %v", err)
	}
}

func TestDeleteUser(t *testing.T) {
	ctx := context.Background()
	store := &fakeStore{}

	for _, email := range []string{"a@example.com", "b@example.com"} {
		c, _, _ := newTestCLI(store, "", "password123", "password123")
		if err := c.run(ctx, []string{"create-user", email}); err != nil {
			t.Fatal(err)
		}
	}

	// 確認で y 以外なら消さない
	for _, answer := range []string{"n\n", "\n", ""} {
		c, _, _ := newTestCLI(store, answer)
		if err := c.run(ctx, []string{"delete-user", "a@example.com"}); err == nil {
			t.Fatalf("answer %q must cancel", answer)
		}
	}

	if len(store.users) != 2 {
		t.Fatalf("users = %d", len(store.users))
	}

	c, out, _ := newTestCLI(store, "y\n")
	if err := c.run(ctx, []string{"delete-user", "a@example.com"}); err != nil {
		t.Fatal(err)
	}

	if len(store.users) != 1 || !strings.Contains(out.String(), "削除しました") {
		t.Fatalf("users = %+v out = %q", store.users, out.String())
	}

	// 最後の 1 人は注意を出す。--yes なら確認しない
	c, _, errOut := newTestCLI(store, "")
	if err := c.run(ctx, []string{"delete-user", "--yes", "b@example.com"}); err != nil {
		t.Fatal(err)
	}

	if len(store.users) != 0 || !strings.Contains(errOut.String(), "最後の管理ユーザー") {
		t.Fatalf("users = %+v errOut = %q", store.users, errOut.String())
	}
}

func TestListUsers(t *testing.T) {
	store := &fakeStore{}

	c, out, _ := newTestCLI(store, "")
	if err := c.run(context.Background(), []string{"list-users"}); err != nil || !strings.Contains(out.String(), "いません") {
		t.Fatalf("empty: %v %q", err, out.String())
	}

	store.users = []*repository.User{{ID: 1, Name: "admin", Email: "admin@example.com", Password: "secret-hash"}}

	c, out, _ = newTestCLI(store, "")
	if err := c.run(context.Background(), []string{"list-users"}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "admin@example.com") || strings.Contains(out.String(), "secret-hash") {
		t.Fatalf("out = %q", out.String())
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"unknown"},
		{"create-user"},
		{"create-user", "a@example.com", "b@example.com"},
		{"change-password"},
		{"delete-user", "--force", "a@example.com"},
		{"list-users", "extra"},
	} {
		c, _, _ := newTestCLI(&fakeStore{}, "")
		if err := c.run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}
