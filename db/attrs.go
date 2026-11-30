package db

import (
	"fmt"

	"github.com/siherrmann/miner/core/knowledge"
)

// setFolderAttr runs set, the change of an attribute of the folder path, on
// the knowledge workspace, after the check every change of the project
// passes: path is not blacklisted.
func (db *DB) setFolderAttr(path string, set func(*knowledge.Workspace) error) error {
	if db.History == nil {
		return fmt.Errorf("setting the attributes of %s needs the knowledge workspace (open the database for a mutation)", path)
	}
	if err := db.Blacklist.Check(path); err != nil {
		return err
	}
	return set(db.History.Workspace())
}
