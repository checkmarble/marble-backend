package dbmodels

import (
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
)

type DBScenarioPublication struct {
	Id                  string    `db:"id"`
	OrganizationId      uuid.UUID `db:"org_id"`
	ScenarioId          string    `db:"scenario_id"`
	ScenarioIterationId string    `db:"scenario_iteration_id"`
	PublicationAction   string    `db:"publication_action"`
	CreatedAt           time.Time `db:"created_at"`
}

// DBScenarioPublicationWithAuthor is a publication with the user who made it, read as a row of
// the users table.
type DBScenarioPublicationWithAuthor struct {
	DBScenarioPublication
	PublishedBy *DBUserResult `db:"published_by"`
}

const TABLE_SCENARIOS_PUBLICATIONS = "scenario_publications"

var SelectScenarioPublicationColumns = utils.ColumnList[DBScenarioPublication]()

func AdaptScenarioPublication(dto DBScenarioPublicationWithAuthor) (models.ScenarioPublication, error) {
	publishedBy, err := AdaptUserRef(dto.PublishedBy)
	if err != nil {
		return models.ScenarioPublication{}, err
	}
	scenarioPublication := models.ScenarioPublication{
		Id:                  dto.Id,
		OrganizationId:      dto.OrganizationId,
		ScenarioId:          dto.ScenarioId,
		ScenarioIterationId: dto.ScenarioIterationId,
		CreatedAt:           dto.CreatedAt,
		PublicationAction:   models.PublicationActionFrom(dto.PublicationAction),
		PublishedBy:         publishedBy,
	}

	return scenarioPublication, nil
}

type PublishScenarioIterationInput struct {
	OrganizationId      uuid.UUID
	ScenarioIterationId string
	ScenarioId          string
	PublicationAction   models.PublicationAction
}
