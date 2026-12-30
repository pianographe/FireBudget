package repository

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

func (s *Store) GetSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, "SELECT key,value FROM app_settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) UpsertSetting(ctx context.Context, key, value string) error {
	return s.UpsertSettings(ctx, map[string]string{key: value})
}

func (s *Store) UpsertSettings(ctx context.Context, patch map[string]string) error {
	if len(patch) == 0 {
		return nil
	}
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	values := make([]string, len(keys))
	args := make([]any, 0, 2*len(keys))
	for i, k := range keys {
		values[i] = fmt.Sprintf("($%d,$%d)", 2*i+1, 2*i+2)
		args = append(args, k, patch[k])
	}
	_, err := s.pool.Exec(ctx, "INSERT INTO app_settings(key,value) VALUES "+strings.Join(values, ",")+" ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,updated_at=NOW()", args...)
	return err
}
