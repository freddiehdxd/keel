//go:build !keeldev

package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// seed is nil in production builds: there is no seed command.
var seed func(context.Context, *pgxpool.Pool) error
