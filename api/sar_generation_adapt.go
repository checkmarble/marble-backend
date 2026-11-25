package api

import (
	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/sargen"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// The adapters below take usecase types, so they live in api: package dto
// cannot import usecases/sargen (import cycle through repositories).

func adaptSarDeclarationDto(st sargen.DeclarationState) dto.SarDeclarationDto {
	d := st.Declaration
	out := dto.SarDeclarationDto{
		Id: d.Id, CaseId: d.CaseId, FormatKey: d.FormatKey,
		Version: d.Version, Analysis: d.Analysis, ExtraInfo: d.ExtraInfo,
		ExportsCount: st.ExportsCount, LastExportAt: st.LastExportAt,
		Document: dto.AdaptSarDocumentDto(st.Doc),
		Issues:   pure_utils.Map(st.Issues, dto.AdaptSarIssueDto),
		Todo: pure_utils.Map(st.Todo, func(t sargen.TodoItem) dto.SarTodoDto {
			return dto.SarTodoDto{
				Kind: string(t.Kind), Severity: string(t.Severity), Message: t.Message, RefId: t.RefId,
				Paths: pure_utils.Map(t.Paths, func(p core.Path) string { return string(p) }),
			}
		}),
	}
	if st.Format != nil {
		out.FormatStatus = string(st.Format.Status())
	}
	if len(st.Resolved) > 0 {
		out.Resolved = make(map[string]string, len(st.Resolved))
		for k, v := range st.Resolved {
			out.Resolved[string(k)] = string(v)
		}
	}
	return out
}

func adaptSarCandidateDto(c sargen.Candidate) dto.SarCandidateDto {
	return dto.SarCandidateDto{
		Table: c.Ref.Table, ObjectId: c.Ref.ObjectID, Reason: c.Reason, Data: c.Data, Selected: c.Selected,
		AutoAdded: c.AutoAdded, ReachedFrom: dto.AdaptSarReachedFromDto(c.ReachedFrom),
		Links: pure_utils.Map(c.Links, func(l sargen.LinkOption) dto.SarLinkOptionDto {
			return dto.SarLinkOptionDto{Name: l.Name, Kind: l.Kind, TargetTable: l.TargetTable}
		}),
	}
}

func adaptSarNavigateResponse(objs []sargen.Candidate, next *string) dto.SarNavigateResponse {
	return dto.SarNavigateResponse{Objects: pure_utils.Map(objs, adaptSarCandidateDto), NextCursor: next}
}

func adaptSarSelectionAdds(in []dto.SarSelectionAddInput) []sargen.SelectionAdd {
	return pure_utils.Map(in, func(a dto.SarSelectionAddInput) sargen.SelectionAdd {
		out := sargen.SelectionAdd{Ref: core.ObjectRef{Table: a.Table, ObjectID: a.ObjectId}}
		if a.ReachedFrom != nil {
			out.ReachedFrom = &models.SarReachedFrom{
				TableName: a.ReachedFrom.Table, ObjectId: a.ReachedFrom.ObjectId, Link: a.ReachedFrom.Link,
			}
		}
		return out
	})
}

func adaptSarOrgSettingsDto(s models.SarOrgFormatSettings, issues []core.Issue) dto.SarOrgSettingsDto {
	values := s.Values
	if values == nil {
		values = map[string]string{}
	}
	return dto.SarOrgSettingsDto{Values: values, Issues: pure_utils.Map(issues, dto.AdaptSarIssueDto)}
}
