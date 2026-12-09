package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

type ServerPlugin struct {
	Name     string
	Config   map[string][]string
	Position int
}

func listServerPlugins(ctx context.Context, db *sql.DB) ([]ServerPlugin, error) {
	rows, err := db.QueryContext(ctx, "SELECT name, config, position FROM server_plugin ORDER BY position, name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServerPlugin
	for rows.Next() {
		var p ServerPlugin
		var raw string
		if err := rows.Scan(&p.Name, &raw, &p.Position); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &p.Config); err != nil {
			return nil, fmt.Errorf("invalid stored configuration for plugin %q", p.Name)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func storeServerPlugin(ctx context.Context, db *sql.DB, p ServerPlugin) error {
	if p.Config == nil {
		p.Config = map[string][]string{}
	}
	raw, err := json.Marshal(p.Config)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "INSERT INTO server_plugin (name, config, position) VALUES ($1, $2, $3) ON CONFLICT (name) DO UPDATE SET config = excluded.config, position = excluded.position", p.Name, string(raw), p.Position)
	return err
}

func listServerSettings(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT key, value FROM server_setting")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

func listServerPluginData(ctx context.Context, db *sql.DB, plugin string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT key, value FROM server_plugin_data WHERE plugin = $1", plugin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

func storeServerPluginData(ctx context.Context, db *sql.DB, plugin, key, value string) error {
	_, err := db.ExecContext(ctx, "INSERT INTO server_plugin_data (plugin, key, value) VALUES ($1, $2, $3) ON CONFLICT (plugin, key) DO UPDATE SET value = excluded.value", plugin, key, value)
	return err
}

func deleteServerPluginData(ctx context.Context, db *sql.DB, plugin, key string) error {
	_, err := db.ExecContext(ctx, "DELETE FROM server_plugin_data WHERE plugin = $1 AND key = $2", plugin, key)
	return err
}
