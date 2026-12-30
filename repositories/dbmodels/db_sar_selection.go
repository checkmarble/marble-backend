package dbmodels

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

const (
	TABLE_SAR_DECLARATION_SELECTIONS           = "sar_declaration_selections"
	TABLE_SAR_DECLARATION_SELECTION_EXCLUSIONS = "sar_declaration_selection_exclusions"
)

// DBSarSelectionExclusion is an object removed by the analyst although it had
// been added automatically.
type DBSarSelectionExclusion struct {
	TableName string `db:"table_name"`
	ObjectId  string `db:"object_id"`
}

type DBSarSelectedObject struct {
	Id               uuid.UUID       `db:"id"`
	DeclarationId    uuid.UUID       `db:"declaration_id"`
	TableName        string          `db:"table_name"`
	ObjectId         string          `db:"object_id"`
	Snapshot         json.RawMessage `db:"snapshot"`
	Origin           string          `db:"origin"`
	SourceDecisionId *uuid.UUID      `db:"source_decision_id"`
	ReachedFrom      json.RawMessage `db:"reached_from"`
	AutoAdded        bool            `db:"auto_added"`
	CreatedAt        time.Time       `db:"created_at"`
}

var SarSelectionColumns = utils.ColumnList[DBSarSelectedObject]()

func AdaptSarSelectedObject(db DBSarSelectedObject) (models.SarSelectedObject, error) {
	out := models.SarSelectedObject{
		Id:               db.Id,
		DeclarationId:    db.DeclarationId,
		TableName:        db.TableName,
		ObjectId:         db.ObjectId,
		CreatedAt:        db.CreatedAt,
		AutoAdded:        db.AutoAdded,
		Origin:           models.SarSnapshotOrigin(db.Origin),
		SourceDecisionId: db.SourceDecisionId,
	}
	if err := json.Unmarshal(db.Snapshot, &out.Snapshot); err != nil {
		return models.SarSelectedObject{}, errors.Wrap(err, "invalid sar selection snapshot")
	}
	if len(db.ReachedFrom) > 0 && string(db.ReachedFrom) != "null" {
		var rf models.SarReachedFrom
		if err := json.Unmarshal(db.ReachedFrom, &rf); err != nil {
			return models.SarSelectedObject{}, errors.Wrap(err, "invalid sar selection reached_from")
		}
		out.ReachedFrom = &rf
	}
	return out, nil
}
