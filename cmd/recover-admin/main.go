package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/term"
	"wmp/internal/auth"
)

type adminAccount struct {
	ID     string
	OrgID  string
	Email  string
	Name   string
	Status string
	Roles  string
}

func main() {
	newEmail := flag.String("new-email", "", "new sign-in email for the existing admin account")
	flag.Parse()

	if err := run(*newEmail); err != nil {
		fmt.Fprintln(os.Stderr, "admin recovery failed:", err)
		os.Exit(1)
	}
}

func run(newEmail string) error {
	newEmail = auth.NormalizeEmail(newEmail)
	if !auth.ValidateEmail(newEmail) {
		return errors.New("provide a valid -new-email address")
	}

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		return errors.New("DATABASE_URL must be set to the Render External Database URL")
	}
	parsedURL, err := url.Parse(databaseURL)
	if err != nil {
		return errors.New("DATABASE_URL is not a valid URL")
	}
	fmt.Printf("Database target: %s%s\n", parsedURL.Host, parsedURL.EscapedPath())

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("create database connection: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}

	var orgID string
	if err := pool.QueryRow(ctx, `
		SELECT id::text
		FROM organizations
		ORDER BY created_at ASC
		LIMIT 1
	`).Scan(&orgID); err != nil {
		return fmt.Errorf("find default organization: %w", err)
	}

	accounts, err := listAdmins(ctx, pool, orgID)
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		return errors.New("no ADMIN or OWNER accounts exist in the default organization")
	}

	fmt.Println("Privileged accounts in the default organization:")
	for i, account := range accounts {
		fmt.Printf("  %d) %s (%s) [%s, %s]\n", i+1, account.Email, account.Name, account.Roles, account.Status)
	}

	reader := bufio.NewReader(os.Stdin)
	fmt.Print("Select the account number to recover: ")
	selection, err := readLine(reader)
	if err != nil {
		return err
	}
	index, err := strconv.Atoi(selection)
	if err != nil || index < 1 || index > len(accounts) {
		return errors.New("invalid account selection")
	}
	account := accounts[index-1]
	if account.Status != auth.UserStatusActive && account.Status != auth.UserStatusInvited {
		return fmt.Errorf("selected account status is %s; only ACTIVE or INVITED accounts can be recovered", account.Status)
	}

	confirmationWord := "RESET"
	if account.Status == auth.UserStatusInvited {
		confirmationWord = "ACTIVATE"
		fmt.Printf("This will activate and verify the invited account %s, change its email to %s, revoke its refresh sessions, and require a password change at next sign-in.\n", account.Email, newEmail)
	} else {
		fmt.Printf("This will change %s to %s, revoke its refresh sessions, and require a password change at next sign-in.\n", account.Email, newEmail)
	}
	fmt.Printf("Type %s to continue: ", confirmationWord)
	confirmation, err := readLine(reader)
	if err != nil {
		return err
	}
	if confirmation != confirmationWord {
		return errors.New("cancelled; no changes made")
	}

	password, err := readNewPassword()
	if err != nil {
		return err
	}
	passwordHash, err := auth.HashPassword(string(password))
	zero(password)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	if err := resetAdmin(ctx, pool, account, newEmail, passwordHash); err != nil {
		return err
	}
	fmt.Printf("Recovered %s. Sign in with the new email and the temporary password you entered; change it immediately after sign-in.\n", newEmail)
	return nil
}

func listAdmins(ctx context.Context, pool *pgxpool.Pool, orgID string) ([]adminAccount, error) {
	rows, err := pool.Query(ctx, `
		SELECT u.id::text, u.org_id::text, u.email, u.full_name, u.status,
		       string_agg(DISTINCT r.name, ', ' ORDER BY r.name)
		FROM users u
		JOIN user_roles ur ON ur.user_id = u.id AND ur.org_id = u.org_id
		JOIN roles r ON r.id = ur.role_id
		WHERE u.org_id = $1::uuid
		  AND r.name IN ('ADMIN', 'OWNER')
		GROUP BY u.id, u.org_id, u.email, u.full_name, u.status
		ORDER BY u.email
	`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list privileged accounts: %w", err)
	}
	defer rows.Close()

	var accounts []adminAccount
	for rows.Next() {
		var account adminAccount
		if err := rows.Scan(&account.ID, &account.OrgID, &account.Email, &account.Name, &account.Status, &account.Roles); err != nil {
			return nil, fmt.Errorf("read privileged account: %w", err)
		}
		accounts = append(accounts, account)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate privileged accounts: %w", err)
	}
	return accounts, nil
}

func readLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", fmt.Errorf("read input: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func readNewPassword() ([]byte, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, errors.New("run this command from an interactive terminal so the password is not echoed")
	}

	fmt.Print("Temporary password (input hidden): ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return nil, fmt.Errorf("read password: %w", err)
	}
	fmt.Print("Confirm temporary password (input hidden): ")
	confirmation, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		zero(password)
		return nil, fmt.Errorf("confirm password: %w", err)
	}
	if string(password) != string(confirmation) {
		zero(password)
		zero(confirmation)
		return nil, errors.New("passwords do not match")
	}
	zero(confirmation)
	if message := auth.ValidatePassword(string(password)); message != "" {
		zero(password)
		return nil, errors.New(message)
	}
	return password, nil
}

func resetAdmin(ctx context.Context, pool *pgxpool.Pool, account adminAccount, newEmail, passwordHash string) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin recovery transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentEmail, status string
	if err := tx.QueryRow(ctx, `
		SELECT email, status
		FROM users
		WHERE id = $1::uuid AND org_id = $2::uuid
		FOR UPDATE
	`, account.ID, account.OrgID).Scan(&currentEmail, &status); err != nil {
		return fmt.Errorf("lock selected account: %w", err)
	}
	if status != auth.UserStatusActive && status != auth.UserStatusInvited {
		return fmt.Errorf("account status changed to %s; no changes made", status)
	}
	if auth.NormalizeEmail(currentEmail) != auth.NormalizeEmail(account.Email) {
		return errors.New("selected account email changed; rerun the command and select it again")
	}

	var stillPrivileged bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM user_roles ur
			JOIN roles r ON r.id = ur.role_id
			WHERE ur.org_id = $1::uuid
			  AND ur.user_id = $2::uuid
			  AND r.name IN ('ADMIN', 'OWNER')
		)
	`, account.OrgID, account.ID).Scan(&stillPrivileged); err != nil {
		return fmt.Errorf("verify admin role: %w", err)
	}
	if !stillPrivileged {
		return errors.New("selected account no longer has ADMIN or OWNER role; no changes made")
	}

	var emailInUse bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM users
			WHERE org_id = $1::uuid
			  AND lower(email) = lower($2)
			  AND id <> $3::uuid
		)
	`, account.OrgID, newEmail, account.ID).Scan(&emailInUse); err != nil {
		return fmt.Errorf("check new email: %w", err)
	}
	if emailInUse {
		return errors.New("the new email is already used by another account in this organization")
	}

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET email = $2,
		    password_hash = $3,
		    status = 'ACTIVE',
		    email_verified_at = COALESCE(email_verified_at, $4),
		    must_change_password = true,
		    failed_login_count = 0,
		    failed_window_start = NULL,
		    locked_until = NULL,
		    updated_at = $4
		WHERE id = $1::uuid AND org_id = $5::uuid
	`, account.ID, newEmail, passwordHash, now, account.OrgID); err != nil {
		return fmt.Errorf("update account credentials: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE refresh_tokens
		SET revoked_at = $2
		WHERE user_id = $1::uuid AND revoked_at IS NULL
	`, account.ID, now); err != nil {
		return fmt.Errorf("revoke existing sessions: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE otp_codes
		SET invalidated_at = $2
		WHERE user_id = $1::uuid
		  AND used_at IS NULL
		  AND invalidated_at IS NULL
	`, account.ID, now); err != nil {
		return fmt.Errorf("invalidate existing OTPs: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_log (org_id, user_id, channel, action, entity, entity_id, before, after, request_id)
		VALUES (
			$1::uuid, $2::uuid, 'system', 'auth.admin_recovery', 'user', $2,
			jsonb_build_object('email', $3::text, 'status', $5::text),
			jsonb_build_object('email', $4::text, 'status', 'ACTIVE', 'must_change_password', true),
			'local-admin-recovery'
		)
	`, account.OrgID, account.ID, currentEmail, newEmail, status); err != nil {
		return fmt.Errorf("record recovery audit: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit recovery transaction: %w", err)
	}
	return nil
}

func zero(value []byte) {
	for i := range value {
		value[i] = 0
	}
}
