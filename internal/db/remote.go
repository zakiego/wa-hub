package db

import "errors"

// openRemote is replaced by the Lumbung client.
func openRemote(cfg Config, account string) (DB, error) {
	return nil, errors.New("db: Lumbung is not supported yet")
}
