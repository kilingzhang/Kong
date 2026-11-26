package kongd

import "kong/internal/kongdb"

func loadOrCreateHostID(stateDir string) (string, error) {
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	row, _, err := ensureNodeIdentity(db)
	if err != nil {
		return "", err
	}
	return row.HostID, nil
}

func readConfigValueFromDB(pathOrDir, key string) (string, bool, error) {
	db, err := kongdb.OpenStateDir(pathOrDir)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = db.Close() }()
	r, ok, gErr := db.GetConfig(key)
	return r.ValueJSON, ok, gErr
}

func putRawConfigInDB(pathOrDir, key, rawJSON string) error {
	db, err := kongdb.OpenStateDir(pathOrDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.PutConfig(kongdb.ConfigRow{Key: key, Revision: 1, UpdatedAtMs: 1, ValueJSON: rawJSON})
}
