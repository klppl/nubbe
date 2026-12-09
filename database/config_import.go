package database

import (
	"context"
	"database/sql"
	"fmt"
)

type configExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type AccountConfigImport struct {
	Profile  UserUpdate
	Networks []ConfigImportNetwork
	Settings []PluginData
}

type ConfigImportNetwork struct {
	Network  Network
	Channels []Channel
	Settings []PluginData
}

func (db *SqliteDB) ImportAccountConfig(ctx context.Context, userID int64, plan *AccountConfigImport) error {
	return importAccountConfig(ctx, db.db, userID, plan, storeNetworkSqlite, storeChannelSqlite)
}

func (db *PostgresDB) ImportAccountConfig(ctx context.Context, userID int64, plan *AccountConfigImport) error {
	return importAccountConfig(ctx, db.db, userID, plan, storeNetworkPostgres, storeChannelPostgres)
}

func importAccountConfig(ctx context.Context, db *sql.DB, userID int64, plan *AccountConfigImport,
	storeNetwork func(context.Context, configExecutor, int64, *Network) error,
	storeChannel func(context.Context, configExecutor, int64, *Channel) error,
) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := updateUser(ctx, tx, userID, plan.Profile); err != nil {
		return err
	}
	writeSettings := func(networkID int64, settings []PluginData) error {
		for _, row := range settings {
			if _, err := tx.ExecContext(ctx, `INSERT INTO "PluginData" ("user", plugin, network, kind, key, value)
                VALUES ($1, $2, $3, $4, $5, $6)`, userID, row.Plugin, networkID, PluginDataKindSetting, row.Key, row.Value); err != nil {
				return err
			}
		}
		return nil
	}
	if err := writeSettings(0, plan.Settings); err != nil {
		return fmt.Errorf("import account plugin settings: %w", err)
	}
	for i := range plan.Networks {
		entry := &plan.Networks[i]
		if err := storeNetwork(ctx, tx, userID, &entry.Network); err != nil {
			return fmt.Errorf("import network %d: %w", i+1, err)
		}
		for j := range entry.Channels {
			if err := storeChannel(ctx, tx, entry.Network.ID, &entry.Channels[j]); err != nil {
				return fmt.Errorf("import network %d channel %d: %w", i+1, j+1, err)
			}
		}
		if err := writeSettings(entry.Network.ID, entry.Settings); err != nil {
			return fmt.Errorf("import network %d plugin settings: %w", i+1, err)
		}
	}
	return tx.Commit()
}
