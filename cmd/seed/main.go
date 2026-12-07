package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"wmp/internal/auth"
	"wmp/internal/config"
)

type devUserSeed struct {
	Email    string
	FullName string
	Role     string
}

// Local development seed command: idempotently creates the default organization and one ACTIVE user per SRS role.
func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	devPassword := os.Getenv("SEED_DEV_PASSWORD")
	if devPassword == "" {
		devPassword = "DevPassword#2026"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	var orgID string
	err = pool.QueryRow(ctx, `SELECT id::text FROM organizations ORDER BY created_at ASC LIMIT 1`).Scan(&orgID)
	if err != nil {
		err = pool.QueryRow(ctx, `
			INSERT INTO organizations (name, timezone)
			VALUES ($1, $2)
			RETURNING id::text
		`, cfg.DefaultOrgName, cfg.DefaultTimezone).Scan(&orgID)
		if err != nil {
			log.Fatalf("seed org: %v", err)
		}
	}

	pwHash, err := auth.HashPassword(devPassword)
	if err != nil {
		log.Fatalf("hash seed password: %v", err)
	}

	seeds := []devUserSeed{
		{Email: "owner@simbatech.local", FullName: "Org Owner", Role: "OWNER"},
		{Email: "admin@simbatech.local", FullName: "System Admin", Role: "ADMIN"},
		{Email: "manager@simbatech.local", FullName: "Engineering Manager", Role: "MANAGER"},
		{Email: "lead@simbatech.local", FullName: "Team Lead", Role: "TEAM_LEAD"},
		{Email: "member@simbatech.local", FullName: "Intern Member", Role: "MEMBER"},
		{Email: "guest@simbatech.local", FullName: "External Guest", Role: "GUEST"},
		{Email: "viewer@simbatech.local", FullName: "Executive Viewer", Role: "VIEWER"},
	}

	for _, s := range seeds {
		var userID string
		err := pool.QueryRow(ctx, `
			INSERT INTO users (org_id, email, full_name, password_hash, status, email_verified_at)
			VALUES ($1::uuid, $2, $3, $4, 'ACTIVE', now())
			ON CONFLICT (org_id, lower(email)) DO UPDATE
			SET full_name = EXCLUDED.full_name
			RETURNING id::text
		`, orgID, s.Email, s.FullName, pwHash).Scan(&userID)
		if err != nil {
			log.Fatalf("seed user %s: %v", s.Email, err)
		}

		_, err = pool.Exec(ctx, `
			INSERT INTO user_roles (org_id, user_id, role_id, scope_type)
			SELECT $1::uuid, $2::uuid, r.id, 'ORGANIZATION'
			FROM roles r
			WHERE r.is_system = true AND r.name = $3
			ON CONFLICT DO NOTHING
		`, orgID, userID, s.Role)
		if err != nil {
			log.Fatalf("seed role %s for %s: %v", s.Role, s.Email, err)
		}
		fmt.Printf("seeded %-10s %s\n", s.Role, s.Email)
	}
}
