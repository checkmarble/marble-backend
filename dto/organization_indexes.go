package dto

import "github.com/checkmarble/marble-backend/models"

type ClientDbIndexDto struct {
	Name        string   `json:"name"`
	TableName   string   `json:"table_name"`
	Definition  string   `json:"definition"`
	IsUnique    bool     `json:"is_unique"`
	Status      string   `json:"status"`
	Phase       *string  `json:"phase"`
	PercentDone *float64 `json:"percent_done"`
	SizeBytes   int64    `json:"size_bytes"`
	Scans       int64    `json:"scans"`
}

func AdaptClientDbIndexDto(idx models.ClientDbIndex) ClientDbIndexDto {
	return ClientDbIndexDto{
		Name:        idx.Name,
		TableName:   idx.TableName,
		Definition:  idx.Definition,
		IsUnique:    idx.IsUnique,
		Status:      string(idx.Status),
		Phase:       idx.Phase,
		PercentDone: idx.PercentDone,
		SizeBytes:   idx.SizeBytes,
		Scans:       idx.Scans,
	}
}
