package integration

// Organization export -> import: the latest version of an organization's configuration must survive the
// trip into a brand new organization. History (older versions, data, results) is not exported.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/sosodev/duration"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/dto"
	scoringdto "github.com/checkmarble/marble-backend/dto/scoring"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
)

// Names of the fixtures that the import is expected to treat specially.
const (
	replacedListName    = "blacklist_Card_tokens" // soft-deleted while used by a rule, then recreated
	ignoreListName      = "screening ignore list" // soft-deleted, only used by a screening preprocessing
	unusedListName      = "unused list"           // soft-deleted and not referenced
	deletedObjectTag    = "retired segment"
	deletedCaseTag      = "legacy case tag"
	archivedCaseInbox   = "Former fraud desk"      // used by a workflow action
	archivedCsInbox     = "Former monitoring desk" // used by a continuous screening config
	abandonedInbox      = "Abandoned inbox"        // archived and not referenced
	germanScenario      = "German - Validate card payouts"
	sepaScenario        = "Validate SEPA Payouts"
	draftOnlyScenario   = "Draft only scenario"
	unpublishedScenario = "Unpublished scenario"
	disabledCsConfig    = "Disabled monitoring"
	archivedField       = "nickname" // deleted from the data model, but still listed in its options
)

func TestOrgImportExport_RoundTrip(t *testing.T) {
	dropEnqueuedJobs(t)
	deployment := orgExportDeployment(t)
	sourceId := newSourceOrg(t, deployment)

	spec := exportOrg(t, deployment, sourceId)
	targetId, err := importOrg(t, deployment, asNewOrg(spec))
	require.NoError(t, err)

	source := snapshotOrg(t, sourceId, nil)
	target := snapshotOrg(t, targetId, source.ids)
	expected := expectedAfterImport(t, source)

	for _, table := range orgSnapshotTables {
		t.Run(table.name, func(t *testing.T) {
			compareRows(t, table.name, expected.rows[table.name], target.rows[table.name])
		})
	}

	// Navigation options are indexes of the client database, not rows of the marble database.
	t.Run("navigation_options", func(t *testing.T) {
		exported := explicitNavigationOptions(spec.DataModel)
		require.Contains(t, exported, "companies.object_id -> users.company_id by updated_at")

		assert.ElementsMatch(t, exported, explicitNavigationOptions(exportOrg(t, deployment, targetId).DataModel))
	})

	// Properties that are not columns of the marble database: unicity comes from the client database
	// indexes, link types are derived from the pivots.
	t.Run("data_model_unicity_and_link_types", func(t *testing.T) {
		exportedTarget := exportOrg(t, deployment, targetId)

		assert.Equal(t, unicityByField(spec.DataModel), unicityByField(exportedTarget.DataModel))
		assert.Equal(t, linkTypesByName(spec.DataModel), linkTypesByName(exportedTarget.DataModel))
	})
}

func TestOrgImportExport_Archetypes(t *testing.T) {
	dropEnqueuedJobs(t)
	entries, err := usecases.ARCHETYPES.ReadDir("archetypes")
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".json")

		t.Run(name, func(t *testing.T) {
			orgId := importArchetype(t, testUsecases, name)

			// every table groups its decisions on a pivot: its own object_id unless it belongs to a parent
			assert.Equal(t, []string{
				"accounts: object_id",
				"companies: object_id",
				"transactions: transactions.transactions_accounts>accounts.accounts_companies",
				"users: object_id",
			}, queryStrings(t, `select t.name || ': ' || coalesce((select f.name from data_model_fields f where f.id = x.field_id), '') ||
					coalesce((select string_agg(c.name || '.' || l.name, '>' order by p.n)
						from unnest(x.path_link_ids) with ordinality p(id, n)
						join data_model_links l on l.id = p.id
						join data_model_tables c on c.id = l.child_table_id), '')
				from data_model_tables t
				left join data_model_pivots x on x.base_table_id = t.id and x.deleted_at is null
				where t.organization_id = $1 order by 1`, orgId))
		})
	}
}

func TestOrgImportExport_EdgeCases(t *testing.T) {
	dropEnqueuedJobs(t)
	deployment := orgExportDeployment(t)

	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"tables linked both ways", func(t *testing.T) {
			sourceId := newEmptyOrg(t, deployment)
			dataModel := asOrgAdmin(t, deployment, sourceId).NewDataModelUseCase()

			for _, table := range []string{"first", "second"} {
				_, err := dataModel.CreateDataModelTable(orgAdminCtx(t, sourceId), sourceId, models.CreateTableInput{
					Name:         table,
					SemanticType: models.SemanticTypeOther,
					Fields: []models.CreateFieldInput{
						{Name: "object_id", DataType: models.String},
						{Name: "updated_at", DataType: models.Timestamp},
						{Name: "other_id", DataType: models.String, Nullable: true},
					},
				})
				require.NoError(t, err)
			}
			for _, link := range [][2]string{{"first", "second"}, {"second", "first"}} {
				child, parent := link[0], link[1]
				_, err := dataModel.CreateDataModelLink(orgAdminCtx(t, sourceId), models.DataModelLinkCreateInput{
					OrganizationID: sourceId,
					Name:           child + "_to_" + parent,
					LinkType:       models.LinkTypeRelated,
					ParentTableID:  tableId(t, sourceId, parent),
					ParentFieldID:  fieldId(t, sourceId, parent, "object_id"),
					ChildTableID:   tableId(t, sourceId, child),
					ChildFieldID:   fieldId(t, sourceId, child, "other_id"),
				})
				require.NoError(t, err)
			}

			spec := exportOrg(t, deployment, sourceId)
			targetId, err := importOrg(t, deployment, asNewOrg(spec))
			require.NoError(t, err)

			assert.ElementsMatch(t, []string{
				"first_to_second: first.other_id -> second.object_id",
				"second_to_first: second.other_id -> first.object_id",
			}, linkEndpoints(exportOrg(t, deployment, targetId).DataModel))
		}},

		{"account table belonging to a party only through a multi-link pivot", func(t *testing.T) {
			// The only pivot of the archetype goes transactions -> accounts -> companies, so the link from
			// accounts to companies is belongs_to without having a single-link pivot of its own.
			sourceId := importArchetype(t, deployment, "org")
			ctx := orgAdminCtx(t, sourceId)
			dataModel := asOrgAdmin(t, deployment, sourceId).NewDataModelUseCase()
			keep := pure_utils.Null[string]{}
			noFtm := pure_utils.Null[models.FollowTheMoneyEntity]{}
			noSemantic := pure_utils.Null[models.SemanticType]{}

			require.NoError(t, dataModel.UpdateDataModelField(ctx, fieldId(t, sourceId, "companies", "name"),
				models.UpdateFieldInput{SemanticType: pure_utils.NullFrom(models.FieldSemanticTypeName)}))
			require.NoError(t, dataModel.UpdateDataModelTable(ctx, tableId(t, sourceId, "companies"), nil,
				noFtm, keep, pure_utils.NullFrom(models.SemanticTypeCompany), keep, keep))
			// written directly: changing the ordering field through the usecase enqueues a job that the test
			// harness does not register
			require.NoError(t, deployment.Repositories.MarbleDbRepository.UpdateDataModelTable(ctx,
				marbleExec(deployment), tableId(t, sourceId, "accounts"), nil, noFtm, keep, noSemantic, keep,
				pure_utils.NullFrom("created_at"), nil, nil))
			require.NoError(t, dataModel.UpdateDataModelTable(ctx, tableId(t, sourceId, "accounts"), nil,
				noFtm, keep, pure_utils.NullFrom(models.SemanticTypeAccount), keep, keep))

			spec := exportOrg(t, deployment, sourceId)
			require.Equal(t, string(models.LinkTypeBelongsTo), linkTypesByName(spec.DataModel)["accounts_companies"])

			targetId, err := importOrg(t, deployment, asNewOrg(spec))
			require.NoError(t, err)

			target := exportOrg(t, deployment, targetId)
			assert.Equal(t, linkTypesByName(spec.DataModel), linkTypesByName(target.DataModel))
			source := snapshotOrg(t, sourceId, nil)
			compareRows(t, "data_model_pivots", source.rows["data_model_pivots"],
				snapshotOrg(t, targetId, source.ids).rows["data_model_pivots"])
		}},

		{"links with the same name on different tables", func(t *testing.T) {
			sourceId := importArchetype(t, deployment, "org")
			execSql(t, `update data_model_links set name = 'accounts_companies'
				where organization_id = $1 and name = 'users_companies'`, sourceId)

			// users get a pivot through their link, so that both links are used by a pivot path
			repo := deployment.Repositories.MarbleDbRepository
			execSql(t, `update data_model_pivots set deleted_at = now() where base_table_id = $1`,
				tableId(t, sourceId, "users"))
			require.NoError(t, repo.CreatePivot(context.Background(), marbleExec(deployment), uuid.NewString(),
				models.CreatePivotInput{
					OrganizationId: sourceId,
					BaseTableId:    tableId(t, sourceId, "users"),
					PathLinkIds: []string{queryString(t, `select id::text from data_model_links where child_table_id = $1`,
						tableId(t, sourceId, "users"))},
				}))
			require.NoError(t, repo.DeleteDataModelCache(context.Background(), marbleExec(deployment)))

			spec := exportOrg(t, deployment, sourceId)
			targetId, err := importOrg(t, deployment, asNewOrg(spec))
			require.NoError(t, err)

			source := snapshotOrg(t, sourceId, nil)
			target := snapshotOrg(t, targetId, source.ids)
			for _, table := range []string{"data_model_links", "data_model_pivots"} {
				compareRows(t, table, source.rows[table], target.rows[table])
			}
		}},

		{"table with a lifecycle", func(t *testing.T) {
			spec := asNewOrg(exportOrg(t, deployment, importArchetype(t, deployment, "org")))
			year, err := duration.Parse("P1Y")
			require.NoError(t, err)
			users := slices.IndexFunc(spec.DataModel.Tables, func(table dto.Table) bool { return table.Name == "users" })
			spec.DataModel.Tables[users].Lifecycle = models.TableLifecycle{Enabled: true, DeleteStaleRowsAfter: year}

			targetId, err := importOrg(t, deployment, spec)
			require.NoError(t, err)

			// without the indexes provisioned by this job, the data purge of the organization is cancelled
			assert.Equal(t, []string{tableId(t, targetId, "users")}, queryStrings(t,
				`select args->>'table_id' from river_job where kind = $1 and args->>'org_id' = $2`,
				models.LifecycleIndexProvisionArgs{}.Kind(), targetId.String()))

			day, err := duration.Parse("P1D")
			require.NoError(t, err)
			spec.DataModel.Tables[users].Lifecycle.DeleteStaleRowsAfter = day

			_, err = importOrg(t, deployment, asNewOrg(spec))
			assert.ErrorIs(t, err, models.BadParameterError)
		}},

		{"screening config while the target has no screening provider", func(t *testing.T) {
			sourceId := importArchetype(t, deployment, "org")
			addScreeningConfig(t, deployment, liveIterationId(t, sourceId, germanScenario),
				models.UpdateScreeningConfigInput{
					Name:          utils.Ptr("merchant screening"),
					Query:         map[string]ast.Node{"name": payload("card_merchant_name")},
					Filters:       screeningFilters(),
					ForcedOutcome: utils.Ptr(models.BlockAndReview),
				})
			addWorkflow(t, deployment, sourceId, germanScenario, "on screening hit", false,
				[]workflowCondition{ruleHit(t, sourceId, "screening_configs", germanScenario, "merchant screening")},
				models.WorkflowCreateCase, dto.WorkflowActionCaseParams{
					InboxId: uuid.MustParse(queryString(t, `select id::text from inboxes
						where organization_id = $1 and name = 'AML Compliance'`, sourceId)),
					TagsToAdd: []uuid.UUID{},
				})

			spec := exportOrg(t, deployment, sourceId)
			source := snapshotOrg(t, sourceId, nil)

			for target, targetDeployment := range map[string]usecases.Usecases{
				"without the screening feature": testUsecases,
				"with no provider configured":   screeningDeployment(t, http.DefaultClient, ""),
			} {
				t.Run(target, func(t *testing.T) {
					targetId, warnings := importWithWarnings(t, targetDeployment, asNewOrg(spec))

					require.Len(t, warnings, 1)
					require.Len(t, warnings[models.OrgImportWarningScenarioImportedAsDraft], 1)
					assert.Contains(t, warnings[models.OrgImportWarningScenarioImportedAsDraft][0], germanScenario)

					assert.Equal(t, "draft", queryString(t, `select case when live_scenario_iteration_id is null
						then 'draft' else 'live' end from scenarios where org_id = $1 and name = $2`, targetId, germanScenario))

					// nothing of the scenario is dropped to get there
					imported := snapshotOrg(t, targetId, source.ids)
					for _, table := range []string{
						"scenario_iteration_rules", "screening_configs", "scenario_workflow_rules",
						"scenario_workflow_conditions", "scenario_workflow_actions",
					} {
						compareRows(t, table, rowsOfScenario(source.rows[table], germanScenario),
							rowsOfScenario(imported.rows[table], germanScenario))
					}
				})
			}
		}},

		{"continuous screening and user scoring which the target may not hold", func(t *testing.T) {
			spec := exportOrg(t, deployment, newSourceOrg(t, deployment))
			require.Len(t, spec.ContinuousScreeningConfigs, 2)
			// the source mixes transaction monitoring providers, which no existing organization can hold
			existingOrgSpec := spec
			existingOrgSpec.Scenarios, existingOrgSpec.Workflows = nil, nil
			count := func(table string, orgId uuid.UUID) string {
				return queryString(t, "select count(*)::text from "+table+" where org_id = $1", orgId)
			}
			importAsOrgAdmin := func(t *testing.T, provider models.ScreeningProvider) (uuid.UUID, []string) {
				orgId := newEmptyOrg(t, deployment)
				execSql(t, `update organizations set screening_providers =
					jsonb_build_object('continuous_monitoring', $2::text) where id = $1`, orgId, string(provider))

				orgImport := asOrgAdmin(t, deployment, orgId).NewOrgImportUsecase()
				result, err := orgImport.Import(orgAdminCtx(t, orgId), orgId, existingOrgSpec, false)
				require.NoError(t, err)

				return orgId, pure_utils.Map(result.Warnings,
					func(w models.OrgImportWarning) string { return w.Code })
			}

			t.Run("features not allowed", func(t *testing.T) {
				// no screening provider, which continuous screening requires, and no scoring license
				license := models.NewFullLicense()
				license.UserScoring = false
				target := usecases.NewUsecases(testUsecases.Repositories,
					usecases.WithAppName("marble-test"), usecases.WithLicense(license))

				targetId, warnings := importWithWarnings(t, target, asNewOrg(spec))

				assert.Len(t, warnings[models.OrgImportWarningContinuousScreeningNotAllowed], 2)
				assert.Len(t, warnings[models.OrgImportWarningScoringNotAllowed], 1)
				for _, table := range []string{"continuous_screening_configs", "scoring_settings", "scoring_rulesets"} {
					assert.Equal(t, "0", count(table, targetId), table)
				}
			})

			t.Run("another continuous monitoring provider", func(t *testing.T) {
				orgId, warnings := importAsOrgAdmin(t, models.ScreeningProviderOpenSanctions)

				assert.Equal(t, []string{
					models.OrgImportWarningContinuousScreeningProviderMismatch,
					models.OrgImportWarningContinuousScreeningProviderMismatch,
				}, warnings)
				assert.Equal(t, "0", count("continuous_screening_configs", orgId))
				assert.Equal(t, "2", count("scoring_rulesets", orgId))
			})

			t.Run("org admin of an organization on the same provider", func(t *testing.T) {
				orgId, warnings := importAsOrgAdmin(t, models.ScreeningProviderLexisNexis)

				assert.Empty(t, warnings)
				assert.Equal(t, "2", count("continuous_screening_configs", orgId))
				assert.Equal(t, "2", count("scoring_rulesets", orgId))
			})
		}},

		{"continuous screening and scoring which the source data model no longer supports", func(t *testing.T) {
			sourceId := newSourceOrg(t, deployment)
			// what the product allows afterwards without complaining: every config monitors users, whose
			// FTM properties are removed, and the table of the companies ruleset is deleted
			execSql(t, `update data_model_fields set ftm_property = null
				where table_id = (select id from data_model_tables where organization_id = $1 and name = 'users')`,
				sourceId)
			execSql(t, `update scoring_rulesets set record_type = 'deleted_table'
				where org_id = $1 and record_type = 'companies'`, sourceId)
			require.NoError(t, deployment.Repositories.MarbleDbRepository.DeleteDataModelCache(
				orgAdminCtx(t, sourceId), marbleExec(deployment)))

			targetId, warnings := importWithWarnings(t, deployment, asNewOrg(exportOrg(t, deployment, sourceId)))

			assert.Len(t, warnings[models.OrgImportWarningContinuousScreeningInvalid], 2)
			require.Len(t, warnings[models.OrgImportWarningScoringRulesetInvalid], 1)
			assert.Contains(t, warnings[models.OrgImportWarningScoringRulesetInvalid][0], "deleted_table")
			assert.Equal(t, "0", queryString(t, `select count(*)::text from continuous_screening_configs
				where org_id = $1`, targetId))
			// the rest of the configuration is there, and nothing of the refused ruleset
			assert.Equal(t, []string{"users committed"}, queryStrings(t, `select record_type || ' ' || status
				from scoring_rulesets where org_id = $1`, targetId))
			assert.NotEqual(t, "0", queryString(t, `select count(*)::text from ai_settings where org_id = $1`, targetId))
		}},

		{"into an organization on another transaction monitoring provider", func(t *testing.T) {
			sourceId := importArchetype(t, deployment, "org")
			addScreeningConfig(t, deployment, liveIterationId(t, sourceId, germanScenario),
				models.UpdateScreeningConfigInput{
					Name:     utils.Ptr("merchant screening"),
					Provider: utils.Ptr(models.ScreeningProviderLexisNexis),
					Datasets: []string{},
					Query:    map[string]ast.Node{"name": payload("card_merchant_name")},
					Filters:  screeningFilters(),
				})
			orgId := newEmptyOrg(t, deployment)

			orgImport := asOrgAdmin(t, deployment, orgId).NewOrgImportUsecase()
			_, err := orgImport.Import(orgAdminCtx(t, orgId), orgId, exportOrg(t, deployment, sourceId), false)

			assert.ErrorIs(t, err, models.BadParameterError)
			assert.ErrorContains(t, err, "set the transaction_monitoring screening provider of the organization to lexisnexis")
			assert.Equal(t, "0", queryString(t,
				`select count(*)::text from data_model_tables where organization_id = $1`, orgId))
		}},

		{"references that older exports left dangling", func(t *testing.T) {
			spec := asNewOrg(exportOrg(t, deployment, importArchetype(t, deployment, "org")))
			// they only listed active inboxes and lists, whatever the configuration named
			spec.Inboxes[0].EscalationInboxId = utils.Ptr(uuid.New())
			spec.Scenarios[0].Draft = true
			spec.Scenarios[0].Iteration.ScreeningConfigs = []dto.ScreeningConfig{{
				Name:          utils.Ptr("screening"),
				Preprocessing: &models.ScreeningConfigPreprocessing{IgnoreListId: uuid.NewString()},
			}}

			targetId, warnings := importWithWarnings(t, deployment, spec)

			assert.Len(t, warnings[models.OrgImportWarningInboxEscalationIgnored], 1)
			assert.Len(t, warnings[models.OrgImportWarningIgnoreListIgnored], 1)
			assert.Equal(t, "0", queryString(t, `select count(*)::text from inboxes
				where organization_id = $1 and escalation_inbox_id is not null`, targetId))
			assert.Equal(t, "{}", queryString(t, `select c.preprocessing::text from screening_configs c
				join scenario_iterations i on i.id = c.scenario_iteration_id where i.org_id = $1`, targetId))
		}},

		{"into an organization which already has lists", func(t *testing.T) {
			orgId := newEmptyOrg(t, deployment)
			require.NoError(t, deployment.Repositories.CustomListRepository.CreateCustomList(context.Background(),
				marbleExec(deployment), models.CreateCustomListInput{
					OrganizationId: orgId, Name: "mine", Kind: models.CustomListText,
				}, uuid.NewString()))
			importList := func(list dto.ImportCustomList) error {
				orgImport := asOrgAdmin(t, deployment, orgId).NewOrgImportUsecase()
				_, err := orgImport.Import(orgAdminCtx(t, orgId), orgId,
					dto.OrgImport{CustomLists: []dto.ImportCustomList{list}}, false)
				return err
			}

			// the values of a list of the file cannot be added to a list of another kind
			assert.ErrorIs(t, importList(dto.ImportCustomList{
				CustomList: dto.CustomList{Id: "1", Name: "mine", Kind: "cidrs"}, Values: []string{"10.0.0.0/8"},
			}), models.ConflictError)

			// a deleted list of the file is never merged with the list of the same name
			require.NoError(t, importList(dto.ImportCustomList{
				CustomList: dto.CustomList{Id: "1", Name: "mine", Kind: "text"}, Values: []string{"x"}, Deleted: true,
			}))
			assert.Equal(t, []string{"active: 0 values", "deleted: 1 values"}, queryStrings(t, `
				select case when l.deleted_at is null then 'active' else 'deleted' end || ': ' ||
					(select count(*) from custom_list_values v where v.custom_list_id = l.id) || ' values'
				from custom_lists l where l.organization_id = $1 and l.name = 'mine' order by 1`, orgId))

			// only the missing values are added to a list which already exists
			for _, values := range [][]string{{"a", "b"}, {"b", "c"}} {
				require.NoError(t, importList(dto.ImportCustomList{
					CustomList: dto.CustomList{Id: "1", Name: "mine", Kind: "text"}, Values: values,
				}))
			}
			assert.Equal(t, []string{"a", "b", "c"}, queryStrings(t, `select v.value from custom_list_values v
				join custom_lists l on l.id = v.custom_list_id
				where l.organization_id = $1 and l.name = 'mine' and l.deleted_at is null
				order by v.value`, orgId))
		}},

		{"new organization without admins", func(t *testing.T) {
			spec := asNewOrg(exportOrg(t, deployment, importArchetype(t, deployment, "org")))
			spec.Admins = nil

			_, err := importOrg(t, deployment, spec)
			assert.ErrorIs(t, err, models.BadParameterError)
		}},

		{"workflow pointing at an unknown inbox", func(t *testing.T) {
			spec := asNewOrg(exportOrg(t, deployment, importArchetype(t, deployment, "org")))
			require.NotEmpty(t, spec.Workflows)
			require.NotEmpty(t, spec.Workflows[0].Actions)

			var params dto.WorkflowActionCaseParams
			require.NoError(t, json.Unmarshal(spec.Workflows[0].Actions[0].Params, &params))
			params.InboxId = uuid.New()
			spec.Workflows[0].Actions[0].Params = marshal(t, params)

			_, err := importOrg(t, deployment, spec)
			assert.ErrorIs(t, err, models.BadParameterError)
			assert.Equal(t, "0", queryString(t,
				`select count(*)::text from organizations where name = $1`, spec.Org.Name))
		}},
	}

	for _, c := range cases {
		t.Run(c.name, c.run)
	}
}

// ---------------------------------------------------------------------------------------------------------
// Running exports and imports

// orgExportDeployment is testUsecases plus a screening provider, which publishing a scenario with screening
// and configuring continuous screening require.
func orgExportDeployment(t *testing.T) usecases.Usecases {
	t.Helper()

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(provider.Close)

	return screeningDeployment(t, provider.Client(), provider.URL)
}

// screeningDeployment has the screening feature. Without a provider URL, no screening provider is configured.
func screeningDeployment(t *testing.T, client *http.Client, providerUrl string) usecases.Usecases {
	t.Helper()

	redisServer := miniredis.RunT(t)
	redisClient, err := repositories.NewRedisClient(infra.RedisConfig{Address: redisServer.Addr()})
	require.NoError(t, err)

	firebase := &mocks.FirebaseAdminClient{}
	firebase.On("CreateUser", mock.Anything, mock.Anything, mock.Anything).Return(nil)

	screening := infra.InitializeScreening(context.Background(), client, providerUrl, "", "")
	screening.WithLexisNexisHost(providerUrl, "")

	repos := repositories.NewRepositories(pgPool, infra.GcpConfig{},
		repositories.WithRiverClient(riverClient),
		repositories.WithRedisClient(redisClient),
		repositories.WithOpenSanctions(screening))

	return usecases.NewUsecases(repos,
		usecases.WithAppName("marble-test"),
		usecases.WithLicense(models.NewFullLicense()),
		usecases.WithOpensanctions(true),
		usecases.WithFirebaseAdmin(true, firebase))
}

// dropEnqueuedJobs empties the job queue once the test is done: it is shared by the whole package, and
// other tests assert on every job of a kind.
func dropEnqueuedJobs(t *testing.T) {
	t.Helper()

	t.Cleanup(func() {
		_, err := pgPool.Exec(context.Background(), `delete from river_job`)
		assert.NoError(t, err)
	})
}

func ctxWithCreds(creds models.Credentials) context.Context {
	ctx := utils.StoreLoggerInContext(context.Background(), utils.NewLogger("text"))
	return context.WithValue(ctx, utils.ContextKeyCredentials, creds)
}

func orgAdminCreds(t *testing.T, orgId uuid.UUID) models.Credentials {
	t.Helper()

	return models.Credentials{
		OrganizationId: orgId,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
		ActorIdentity: models.Identity{
			UserId: models.UserId(queryString(t,
				`select id::text from users where organization_id = $1 limit 1`, orgId)),
		},
	}
}

func orgAdminCtx(t *testing.T, orgId uuid.UUID) context.Context {
	t.Helper()
	return ctxWithCreds(orgAdminCreds(t, orgId))
}

func asOrgAdmin(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) *usecases.UsecasesWithCreds {
	t.Helper()
	uc := generateUsecaseWithCreds(deployment, orgAdminCreds(t, orgId))
	return &uc
}

// importOrg creates a new organization from a spec, as a marble admin does.
func importOrg(t *testing.T, deployment usecases.Usecases, spec dto.OrgImport) (uuid.UUID, error) {
	t.Helper()

	admin := generateUsecaseWithCredForMarbleAdmin(deployment)
	orgImport := admin.NewOrgImportUsecase()

	result, err := orgImport.Import(ctxWithCreds(admin.Credentials), uuid.Nil, spec, false)
	return result.OrgId, err
}

// importWithWarnings is importOrg for the imports which must succeed with warnings.
func importWithWarnings(t *testing.T, deployment usecases.Usecases, spec dto.OrgImport) (uuid.UUID, map[string][]string) {
	t.Helper()

	admin := generateUsecaseWithCredForMarbleAdmin(deployment)
	orgImport := admin.NewOrgImportUsecase()
	result, err := orgImport.Import(ctxWithCreds(admin.Credentials), uuid.Nil, spec, false)
	require.NoError(t, err)

	warnings := map[string][]string{}
	for _, warning := range result.Warnings {
		warnings[warning.Code] = append(warnings[warning.Code], warning.Message)
	}

	return result.OrgId, warnings
}

func importArchetype(t *testing.T, deployment usecases.Usecases, name string) uuid.UUID {
	t.Helper()

	admin := generateUsecaseWithCredForMarbleAdmin(deployment)
	orgImport := admin.NewOrgImportUsecase()
	id := uuid.NewString()

	result, err := orgImport.ImportFromArchetype(ctxWithCreds(admin.Credentials), uuid.Nil, dto.ArchetypeApplyDto{
		Name:    name,
		OrgName: "org-" + id,
		Admins:  []dto.CreateUser{{Email: id + "@example.com", FirstName: "Ada", LastName: "Admin"}},
	}, false)
	require.NoError(t, err)

	return result.OrgId
}

func newEmptyOrg(t *testing.T, deployment usecases.Usecases) uuid.UUID {
	t.Helper()

	orgId, err := importOrg(t, deployment, asNewOrg(dto.OrgImport{}))
	require.NoError(t, err)

	return orgId
}

// exportOrg returns the export as the import receives it: after a trip through JSON.
func exportOrg(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) dto.OrgImport {
	t.Helper()

	orgExport := asOrgAdmin(t, deployment, orgId).NewOrgExportUsecase()
	exported, err := orgExport.Export(orgAdminCtx(t, orgId), orgId)
	require.NoError(t, err)

	var spec dto.OrgImport
	require.NoError(t, json.Unmarshal(marshal(t, exported), &spec))

	return spec
}

func asNewOrg(spec dto.OrgImport) dto.OrgImport {
	id := uuid.NewString()
	spec.Org.Name = "copy-" + id
	spec.Admins = []dto.CreateUser{{Email: id + "@example.com", FirstName: "Ada", LastName: "Admin"}}
	return spec
}

// ---------------------------------------------------------------------------------------------------------
// Source organization

// newSourceOrg imports the "org" archetype and then gives a non-default value to every exported setting,
// including references to archived or deleted resources.
func newSourceOrg(t *testing.T, deployment usecases.Usecases) uuid.UUID {
	t.Helper()

	orgId := importArchetype(t, deployment, "org")

	enrichOrgSettings(t, deployment, orgId)
	enrichDataModel(t, deployment, orgId)
	tags := enrichTags(t, deployment, orgId)
	lists := enrichCustomLists(t, deployment, orgId)
	inboxes := enrichInboxes(t, deployment, orgId)
	enrichScenarios(t, deployment, orgId, tags, lists)
	enrichWorkflows(t, deployment, orgId, tags, lists, inboxes)
	enrichContinuousScreening(t, deployment, orgId, inboxes)
	enrichScoring(t, deployment, orgId, lists)
	enrichAiSettings(t, deployment, orgId)

	// archived last: the usecases above require active inboxes
	for _, name := range []string{archivedCaseInbox, archivedCsInbox, abandonedInbox} {
		require.NoError(t, deployment.Repositories.MarbleDbRepository.SoftDeleteInbox(
			context.Background(), marbleExec(deployment), inboxes[name]))
	}

	// several rows were written directly, drop what the usecases may have cached
	for _, id := range queryStrings(t, `select id::text from scenario_iterations where org_id = $1`, orgId) {
		deployment.Repositories.MarbleDbRepository.InvalidateScenarioIterationCache(id)
	}
	require.NoError(t, deployment.Repositories.MarbleDbRepository.DeleteDataModelCache(
		context.Background(), marbleExec(deployment)))

	assertSourceFixture(t, orgId)

	return orgId
}

// assertSourceFixture guards the situations the round trip is meant to cover.
func assertSourceFixture(t *testing.T, orgId uuid.UUID) {
	t.Helper()

	for what, query := range map[string]string{
		"deleted list used by a live rule": `select count(*) from scenario_iteration_rules r
			join scenarios s on s.live_scenario_iteration_id = r.scenario_iteration_id
			join custom_lists l on l.organization_id = s.org_id and l.deleted_at is not null
			where s.org_id = $1 and l.name = '` + replacedListName + `' and r.formula_ast_expression::text like '%' || l.id || '%'`,
		"active list with the name of a deleted one": `select count(*) from custom_lists
			where organization_id = $1 and deleted_at is null and name = '` + replacedListName + `'`,
		"deleted tags": `select count(*) from tags where org_id = $1 and deleted_at is not null`,
		"workflow action on an archived inbox": `select count(*) from scenario_workflow_actions a, inboxes i
			where i.organization_id = $1 and i.status = 'archived' and a.params->>'inbox_id' = i.id::text`,
		"continuous screening on an archived inbox": `select count(*) from continuous_screening_configs c
			join inboxes i on i.id = c.inbox_id where c.org_id = $1 and c.enabled and i.status = 'archived'`,
		"archived scenario": `select count(*) from scenarios where org_id = $1 and archived`,
		"never published scenario with workflows": `select count(*) from scenarios s
			join scenario_workflow_rules w on w.scenario_id = s.id
			where s.org_id = $1 and s.live_scenario_iteration_id is null`,
		"draft on top of a live version": `select count(*) from scenarios s
			join scenario_iterations i on i.scenario_id = s.id and i.version is null
			where s.org_id = $1 and s.live_scenario_iteration_id is not null`,
		"draft ruleset on top of a committed one": `select count(*) from scoring_rulesets d
			join scoring_rulesets c on c.org_id = d.org_id and c.record_type = d.record_type and c.status = 'committed'
			where d.org_id = $1 and d.status = 'draft'`,
		"draft only ruleset": `select count(*) from scoring_rulesets d where d.org_id = $1 and d.status = 'draft'
			and not exists (select 1 from scoring_rulesets c where c.org_id = d.org_id and c.record_type = d.record_type and c.status = 'committed')`,
		"newer version of a live scenario": `select count(*) from scenarios s
			join scenario_iterations l on l.id = s.live_scenario_iteration_id
			join scenario_iterations i on i.scenario_id = s.id and i.version > l.version
			where s.org_id = $1`,
		"removed value of a live list": `select count(*) from custom_list_values v
			join custom_lists l on l.id = v.custom_list_id
			where l.organization_id = $1 and l.deleted_at is null and v.deleted_at is not null`,
		"archived field still in the options": `select count(*) from data_model_fields f
			join data_model_tables t on t.id = f.table_id
			join data_model_options o on o.table_id = t.id and f.id = any(o.field_order)
			where t.organization_id = $1 and f.archived`,
		"disabled continuous screening config": `select count(*) from continuous_screening_configs where org_id = $1 and not enabled`,
	} {
		assert.NotEqual(t, "0", queryString(t, "select ("+query+")::text", orgId), "source fixture lacks: %s", what)
	}
}

func enrichOrgSettings(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) {
	t.Helper()

	input, err := dto.AdaptUpdateOrganizationInput(dto.UpdateOrganizationBodyDto{
		DefaultScenarioTimezone: utils.Ptr("America/New_York"),
		SanctionsThreshold:      utils.Ptr(83),
		SanctionsLimit:          utils.Ptr(17),
		ScreeningProviders: map[string]models.ScreeningProvider{
			string(models.ScreeningFeatureContinuousMonitoring): models.ScreeningProviderLexisNexis,
			string(models.ScreeningFeatureManualSearch):         models.ScreeningProviderLexisNexis,
		},
		AutoAssignQueueLimit:      utils.Ptr(42),
		SentryReplayEnabled:       utils.Ptr(true),
		Environment:               utils.Ptr("demo"),
		SessionMaxAgeSeconds:      pure_utils.NullFrom(7200),
		SessionIdleTimeoutSeconds: pure_utils.NullFrom(900),
	})
	require.NoError(t, err)
	require.NoError(t, deployment.Repositories.MarbleDbRepository.UpdateOrganization(
		context.Background(), marbleExec(deployment), orgId, input))
}

func enrichDataModel(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) {
	t.Helper()

	ctx := orgAdminCtx(t, orgId)
	exec := marbleExec(deployment)
	repo := deployment.Repositories.MarbleDbRepository
	dataModel := asOrgAdmin(t, deployment, orgId).NewDataModelUseCase()

	require.NoError(t, repo.UpdateDataModelField(ctx, exec, fieldId(t, orgId, "users", "name"), models.UpdateFieldInput{
		Description:  utils.Ptr("full name"),
		Alias:        utils.Ptr("Nom"),
		SemanticType: pure_utils.NullFrom(models.FieldSemanticTypeName),
		FTMProperty:  pure_utils.NullFrom(models.FollowTheMoneyPropertyName),
		Metadata:     utils.Ptr(json.RawMessage(`{"display": "bold"}`)),
	}))
	require.NoError(t, repo.UpdateDataModelField(ctx, exec, fieldId(t, orgId, "users", "country"),
		models.UpdateFieldInput{IsEnum: utils.Ptr(true)}))

	month, err := duration.Parse("P30D")
	require.NoError(t, err)
	year, err := duration.Parse("P1Y")
	require.NoError(t, err)

	require.NoError(t, repo.UpdateDataModelTable(ctx, exec, tableId(t, orgId, "users"),
		utils.Ptr("the end users"),
		pure_utils.NullFrom(models.FollowTheMoneyEntityPerson),
		pure_utils.NullFrom("Clients"),
		pure_utils.NullFrom(models.SemanticTypePerson),
		pure_utils.NullFrom("name"),
		pure_utils.NullFrom("created_at"),
		utils.Ptr(json.RawMessage(`{"icon": "user"}`)),
		&models.TableLifecycle{Enabled: true, DeleteStaleRowsAfter: month, DeleteActiveRowsAfter: year}))

	// A unique field other than object_id, and a link targeting it
	taxNumber, err := dataModel.CreateDataModelField(ctx, models.CreateFieldInput{
		TableId: tableId(t, orgId, "companies"), Name: "tax_number", DataType: models.String, Nullable: true,
	})
	require.NoError(t, err)
	require.NoError(t, dataModel.UpdateDataModelField(ctx, taxNumber, models.UpdateFieldInput{IsUnique: utils.Ptr(true)}))
	orgExport := asOrgAdmin(t, deployment, orgId).NewOrgExportUsecase()
	// no require in the condition: it runs in another goroutine
	require.Eventually(t, func() bool {
		exported, err := orgExport.Export(ctx, orgId)
		return err == nil && unicityByField(exported.DataModel)["companies.tax_number"] == "unique"
	}, 10*time.Second, 100*time.Millisecond)

	// Written directly: links targeting another field than object_id can no longer be created through the
	// usecase, but older organizations have them and the import supports them.
	require.NoError(t, repo.CreateDataModelLink(ctx, exec, uuid.NewString(), models.DataModelLinkCreateInput{
		OrganizationID: orgId,
		Name:           "users_by_tax_number",
		ParentTableID:  tableId(t, orgId, "companies"),
		ParentFieldID:  taxNumber,
		ChildTableID:   tableId(t, orgId, "users"),
		ChildFieldID:   fieldId(t, orgId, "users", "zip"),
	}))

	_, err = dataModel.CreateDataModelField(ctx, models.CreateFieldInput{
		TableId: tableId(t, orgId, "users"), Name: archivedField, DataType: models.String, Nullable: true,
	})
	require.NoError(t, err)

	fieldOrder := queryStrings(t, `select f.id::text from data_model_fields f
		where f.table_id = $1 order by f.name desc`, tableId(t, orgId, "users"))
	_, err = dataModel.UpdateDataModelOptions(ctx, orgId, models.UpdateDataModelOptionsRequest{
		TableId:         tableId(t, orgId, "users"),
		DisplayedFields: []string{fieldId(t, orgId, "users", "name"), fieldId(t, orgId, "users", "email")},
		FieldOrder:      fieldOrder,
	})
	require.NoError(t, err)

	// deleting a field that older scenario versions read archives it, and leaves the options untouched
	require.NoError(t, repo.ArchiveDataModelField(ctx, exec,
		models.TableMetadata{ID: tableId(t, orgId, "users")},
		models.FieldMetadata{ID: fieldId(t, orgId, "users", archivedField)}))

	// a navigation option that no link implies (users are ordered by created_at)
	require.NoError(t, dataModel.CreateNavigationOption(ctx, models.CreateNavigationOptionInput{
		Blocking:        true,
		SourceTableId:   tableId(t, orgId, "companies"),
		SourceFieldId:   fieldId(t, orgId, "companies", "object_id"),
		TargetTableId:   tableId(t, orgId, "users"),
		FilterFieldId:   fieldId(t, orgId, "users", "company_id"),
		OrderingFieldId: fieldId(t, orgId, "users", "updated_at"),
	}))
}

type sourceTags struct{ objectLive, objectDeleted, caseLive, caseDeleted string }

func enrichTags(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) sourceTags {
	t.Helper()

	ctx := context.Background()
	exec := marbleExec(deployment)
	repo := deployment.Repositories.MarbleDbRepository
	create := func(name string, target models.TagTarget, deleted bool) string {
		id := uuid.NewString()
		require.NoError(t, repo.CreateTag(ctx, exec, models.CreateTagAttributes{
			OrganizationId: orgId, Name: name, Color: "#123456", Target: target,
		}, id))
		if deleted {
			require.NoError(t, repo.SoftDeleteTag(ctx, exec, id))
		}
		return id
	}

	return sourceTags{
		objectLive:    create("watchlist", models.TagTargetObject, false),
		objectDeleted: create(deletedObjectTag, models.TagTargetObject, true),
		caseLive:      queryString(t, `select id::text from tags where org_id = $1 and name = 'High Risk'`, orgId),
		caseDeleted:   create(deletedCaseTag, models.TagTargetCase, true),
	}
}

type sourceLists struct{ active, deleted, ignore string }

func enrichCustomLists(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) sourceLists {
	t.Helper()

	ctx := context.Background()
	exec := marbleExec(deployment)
	repo := deployment.Repositories.CustomListRepository
	create := func(name string, kind models.CustomListKind, values ...string) string {
		id := uuid.NewString()
		require.NoError(t, repo.CreateCustomList(ctx, exec, models.CreateCustomListInput{
			OrganizationId: orgId, Name: name, Description: "about " + name, Kind: kind,
		}, id))
		require.NoError(t, repo.BatchInsertCustomListValues(ctx, exec, kind, id,
			pure_utils.Map(values, func(v string) models.BatchInsertCustomListValue {
				return models.BatchInsertCustomListValue{Id: uuid.NewString(), Value: v}
			}), nil))
		return id
	}
	named := func(name string) string {
		return queryString(t, `select id::text from custom_lists
			where organization_id = $1 and name = $2 and deleted_at is null`, orgId, name)
	}

	// a value removed from a list that is still in use
	removed := uuid.NewString()
	require.NoError(t, repo.AddCustomListValue(ctx, exec, models.CustomListText, models.AddCustomListValueInput{
		CustomListId: named("High_risk_MCC"), Value: "removed value",
	}, removed, nil))
	require.NoError(t, repo.DeleteCustomListValue(ctx, exec, models.DeleteCustomListValueInput{
		Id: removed, CustomListId: named("High_risk_MCC"),
	}, nil))

	deleted := named(replacedListName)
	require.NoError(t, repo.SoftDeleteCustomList(ctx, exec, deleted))
	create(replacedListName, models.CustomListText, "replacement-token")

	ignore := create(ignoreListName, models.CustomListText, "ltd", "gmbh")
	unused := create(unusedListName, models.CustomListText, "nothing")
	for _, id := range []string{ignore, unused} {
		require.NoError(t, repo.SoftDeleteCustomList(ctx, exec, id))
	}
	create("blocked networks", models.CustomListCidrs, "10.0.0.0/8", "192.168.1.1/32")

	return sourceLists{active: named("High_risk_MCC"), deleted: deleted, ignore: ignore}
}

func enrichInboxes(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) map[string]uuid.UUID {
	t.Helper()

	inboxes := make(map[string]uuid.UUID)
	for _, name := range []string{"Fraud Review", "AML Compliance", "General Review"} {
		inboxes[name] = uuid.MustParse(queryString(t,
			`select id::text from inboxes where organization_id = $1 and name = $2`, orgId, name))
	}
	for _, name := range []string{archivedCaseInbox, archivedCsInbox, abandonedInbox} {
		inboxes[name] = uuid.New()
		require.NoError(t, deployment.Repositories.MarbleDbRepository.CreateInbox(context.Background(),
			marbleExec(deployment), models.CreateInboxInput{OrganizationId: orgId, Name: name}, inboxes[name]))
	}

	execSql(t, `update inboxes set escalation_inbox_id = $2, auto_assign_enabled = true, sla = 5, case_review_manual = true,
		case_review_on_case_created = true, case_review_on_escalate = true where id = $1`,
		inboxes["Fraud Review"], inboxes["AML Compliance"])

	return inboxes
}

func enrichScenarios(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID, tags sourceTags, lists sourceLists) {
	t.Helper()

	ctx := context.Background()
	exec := marbleExec(deployment)
	repo := deployment.Repositories.MarbleDbRepository

	newIteration := func(scenarioId, ruleName string, version int) string {
		iteration, err := repo.CreateScenarioIterationAndRules(ctx, exec, orgId, models.CreateScenarioIterationInput{
			ScenarioId: scenarioId,
			Body: models.CreateScenarioIterationBody{
				TriggerConditionAstExpression: utils.Ptr(valueAbove(10)),
				ScoreReviewThreshold:          utils.Ptr(11),
				ScoreBlockAndReviewThreshold:  utils.Ptr(22),
				ScoreDeclineThreshold:         utils.Ptr(33),
				Rules: []models.CreateRuleInput{{
					OrganizationId: orgId, StableRuleId: uuid.NewString(), Name: ruleName, Description: "d",
					ScoreModifier: 7, RuleGroup: "group", FormulaAstExpression: utils.Ptr(valueAbove(100)),
				}},
			},
		})
		require.NoError(t, err)
		if version > 0 {
			require.NoError(t, repo.CommitScenarioIterationVersion(ctx, exec, iteration.Id,
				models.CommitScenarioIterationInput{Version: version, VersionNote: utils.Ptr("note of " + ruleName)}))
		}
		return iteration.Id
	}
	newScenario := func(name string) string {
		id := uuid.NewString()
		require.NoError(t, repo.CreateScenario(ctx, exec, orgId, models.CreateScenarioInput{
			OrganizationId: orgId, Name: name, Description: "about " + name, TriggerObjectType: "transactions",
		}, id))
		return id
	}

	// History of the German scenario: an older version, the live version, a draft on top
	german := queryString(t, `select id::text from scenarios where org_id = $1 and name = $2`, orgId, germanScenario)
	live := liveIterationId(t, orgId, germanScenario)
	newIteration(german, "rule of an old version", 2)
	execSql(t, `update scenario_iterations set version = 3, schedule = '*/10 * * * *' where id = $1`, live)
	// the live version was rolled back to: a newer one is committed but not live
	newIteration(german, "rule of a newer version", 4)
	newIteration(german, "rule of an unpublished draft", 0)
	execSql(t, `update scenarios set deduplicate_batch_objects = true where id = $1`, german)

	draft := newIteration(newScenario(draftOnlyScenario), "draft rule", 0)
	// configured while the organization used another transaction monitoring provider
	addScreeningConfig(t, deployment, draft, models.UpdateScreeningConfigInput{
		Name:     utils.Ptr("lexisnexis screening"),
		Provider: utils.Ptr(models.ScreeningProviderLexisNexis),
		Datasets: []string{},
		Query:    map[string]ast.Node{"name": payload("card_merchant_name")},
		Filters:  screeningFilters(),
	})
	// configured before the filters existed: datasets only
	addScreeningConfig(t, deployment, draft, models.UpdateScreeningConfigInput{
		Name:     utils.Ptr("legacy screening"),
		Datasets: []string{"eu_fsf"},
		Query:    map[string]ast.Node{"name": payload("card_merchant_name")},
	})

	unpublished := newScenario(unpublishedScenario)
	newIteration(unpublished, "rule of the first version", 1)
	newIteration(unpublished, "rule of the latest version", 2)
	// archived when a field it read was deleted
	archived := newIteration(unpublished, "rule of an archived version", 3)
	execSql(t, `update scenario_iterations set archived = true where id = $1`, archived)

	execSql(t, `update scenarios set archived = true where org_id = $1 and name = $2`, orgId, sepaScenario)

	// A rule reading object tags, one of which no longer exists
	_, err := repo.CreateRules(ctx, exec, []models.CreateRuleInput{{
		Id: uuid.NewString(), OrganizationId: orgId, ScenarioIterationId: live, StableRuleId: uuid.NewString(),
		Name: "tagged record", Description: "d", ScoreModifier: 5, DisplayOrder: 4,
		FormulaAstExpression: &ast.Node{
			Function: ast.FUNC_RECORD_HAS_TAGS,
			NamedChildren: map[string]ast.Node{"config": ast.NewNodeConstant(map[string]any{
				"targetTableName":   "transactions",
				"pathToTarget":      []string{},
				"topicFilters":      []string{tags.objectLive, tags.objectDeleted},
				"linkedTableChecks": []any{},
			})},
		},
	}})
	require.NoError(t, err)

	execSql(t, `update scenario_iteration_rules set ai_description = 'explains ' || name, rule_group = 'group of ' || name
		where scenario_iteration_id = $1`, live)
	// display order is contiguous but the reverse of the creation order
	execSql(t, `update scenario_iteration_rules r set display_order = o.position from (
			select id, row_number() over (order by display_order desc) - 1 as position
			from scenario_iteration_rules where scenario_iteration_id = $1
		) o where o.id = r.id`, live)

	addScreeningConfig(t, deployment, live, models.UpdateScreeningConfigInput{
		Name:          utils.Ptr("merchant screening"),
		Description:   utils.Ptr("screens the merchant"),
		RuleGroup:     utils.Ptr("screening group"),
		ForcedOutcome: utils.Ptr(models.Decline),
		Filters:       screeningFilters(),
		Threshold:     utils.Ptr(77),
		EntityType:    utils.Ptr("Person"),
		TriggerRule: &ast.Node{Function: ast.FUNC_IS_IN_LIST, Children: []ast.Node{
			payload("card_merchant_name"), ast.NewNodeCustomListAccess(lists.active),
		}},
		Query:                    map[string]ast.Node{"name": payload("card_merchant_name")},
		CounterpartyIdExpression: utils.Ptr(payload("card_merchant_id")),
		Preprocessing: &models.ScreeningConfigPreprocessing{
			UseNer: true, NerIgnoreClassification: true, SkipIfUnder: 3, RemoveNumbers: true,
			IgnoreListId: lists.ignore,
		},
		Weights: map[string]float64{"name_match": 0.5},
	})
}

func addScreeningConfig(t *testing.T, deployment usecases.Usecases, iterationId string, input models.UpdateScreeningConfigInput) {
	t.Helper()

	input.StableId = utils.Ptr(uuid.NewString())
	_, err := deployment.Repositories.MarbleDbRepository.CreateScreeningConfig(
		context.Background(), marbleExec(deployment), iterationId, input)
	require.NoError(t, err)
	deployment.Repositories.MarbleDbRepository.InvalidateScenarioIterationCache(iterationId)
}

func enrichWorkflows(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID, tags sourceTags,
	lists sourceLists, inboxes map[string]uuid.UUID,
) {
	t.Helper()

	expression, err := dto.AdaptNodeDto(ast.Node{Function: ast.FUNC_IS_IN_LIST, Children: []ast.Node{
		payload("card_merchant_name"), ast.NewNodeCustomListAccess(lists.active),
	}})
	require.NoError(t, err)

	execSql(t, `update scenario_workflow_rules r set fallthrough = true from scenarios s
		where s.id = r.scenario_id and s.org_id = $1 and s.name = $2`, orgId, germanScenario)

	addWorkflow(t, deployment, orgId, germanScenario, "to the former desk", true,
		[]workflowCondition{{models.WorkflowPayloadEvaluates, dto.WorkflowConditionEvaluatesParams{Expression: expression}}},
		models.WorkflowCreateCase, dto.WorkflowActionCaseParams{
			InboxId:   inboxes[archivedCaseInbox],
			TagsToAdd: []uuid.UUID{uuid.MustParse(tags.caseLive), uuid.MustParse(tags.caseDeleted)},
		})
	addWorkflow(t, deployment, orgId, germanScenario, "on screening hit", false,
		[]workflowCondition{ruleHit(t, orgId, "screening_configs", germanScenario, "merchant screening")},
		models.WorkflowAddToCaseIfPossible, dto.WorkflowActionCaseParams{
			InboxId: inboxes["AML Compliance"], AnyInbox: true, TagsToAdd: []uuid.UUID{},
		})
	addWorkflow(t, deployment, orgId, draftOnlyScenario, "draft workflow", false,
		[]workflowCondition{
			{models.WorkflowConditionOutcomeIn, []string{"review"}},
			ruleHit(t, orgId, "scenario_iteration_rules", draftOnlyScenario, "draft rule"),
		},
		models.WorkflowCreateCase, dto.WorkflowActionCaseParams{
			InboxId: inboxes["Fraud Review"], TagsToAdd: []uuid.UUID{uuid.MustParse(tags.caseLive)},
		})
}

type workflowCondition struct {
	function models.WorkflowConditionType
	params   any
}

func addWorkflow(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID, scenarioName, name string,
	fallThrough bool, conditions []workflowCondition, action models.WorkflowType, params dto.WorkflowActionCaseParams,
) {
	t.Helper()

	ctx := context.Background()
	exec := marbleExec(deployment)
	repo := deployment.Repositories.MarbleDbRepository

	rule, err := repo.InsertWorkflowRule(ctx, exec, models.WorkflowRule{
		ScenarioId: uuid.MustParse(queryString(t,
			`select id::text from scenarios where org_id = $1 and name = $2`, orgId, scenarioName)),
		Name:        name,
		Fallthrough: fallThrough,
	})
	require.NoError(t, err)

	for _, c := range conditions {
		_, err := repo.InsertWorkflowCondition(ctx, exec, models.WorkflowCondition{
			RuleId: rule.Id, Function: c.function, Params: marshal(t, c.params),
		})
		require.NoError(t, err)
	}
	_, err = repo.InsertWorkflowAction(ctx, exec, models.WorkflowAction{
		RuleId: rule.Id, Action: action, Params: marshal(t, params),
	})
	require.NoError(t, err)
}

// ruleHit targets a rule or a screening config, which workflows reference by their stable id.
func ruleHit(t *testing.T, orgId uuid.UUID, table, scenarioName, name string) workflowCondition {
	t.Helper()

	column := map[string]string{"scenario_iteration_rules": "stable_rule_id", "screening_configs": "stable_id"}[table]

	return workflowCondition{models.WorkflowConditionRuleHit, dto.WorkflowConditionRuleHitParams{
		RuleId: []uuid.UUID{uuid.MustParse(queryString(t, fmt.Sprintf(`select x.%s::text from %s x
			join scenario_iterations i on i.id = x.scenario_iteration_id
			join scenarios s on s.id = i.scenario_id
			where s.org_id = $1 and s.name = $2 and x.name = $3`, column, table), orgId, scenarioName, name))},
	}}
}

func enrichContinuousScreening(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID, inboxes map[string]uuid.UUID) {
	t.Helper()

	continuousScreening := asOrgAdmin(t, deployment, orgId).NewContinuousScreeningUsecase()

	for name, inbox := range map[string]string{
		"Users monitoring":       "General Review",
		"Former desk monitoring": archivedCsInbox,
		disabledCsConfig:         "General Review",
	} {
		_, err := continuousScreening.CreateContinuousScreeningConfig(orgAdminCtx(t, orgId),
			models.CreateContinuousScreeningConfig{
				OrgId:          orgId,
				InboxId:        inboxes[inbox],
				Name:           name,
				Description:    "about " + name,
				Algorithm:      "best",
				Datasets:       []string{"eu_fsf"},
				Filters:        *screeningFilters(),
				MatchThreshold: 81,
				MatchLimit:     12,
				ObjectTypes:    []string{"users"},
				Weights:        map[string]float64{"name_match": 0.6},
			})
		require.NoError(t, err)
	}

	execSql(t, `update continuous_screening_configs set enabled = false where org_id = $1 and name = $2`,
		orgId, disabledCsConfig)
}

func enrichScoring(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID, lists sourceLists) {
	t.Helper()

	ctx := orgAdminCtx(t, orgId)
	uc := asOrgAdmin(t, deployment, orgId)

	_, err := uc.NewScoringSettingsUsecase().UpdateSettings(ctx, models.ScoringSettings{MaxRiskLevel: 3})
	require.NoError(t, err)

	rulesets := uc.NewScoringRulesetsUsecase()
	scoreRule := func(name string, condition ast.Node) scoringdto.CreateRuleRequest {
		rule, err := dto.AdaptNodeDto(ast.Node{
			Function:      ast.FUNC_SCORE_COMPUTATION,
			Children:      []ast.Node{condition},
			NamedChildren: map[string]ast.Node{"modifier": ast.NewNodeConstant(10)},
		})
		require.NoError(t, err)

		return scoringdto.CreateRuleRequest{
			StableId:    uuid.New(),
			Name:        name,
			Description: "scores the record",
			RiskType:    "geo_risks",
			Ast:         rule,
		}
	}
	isInList := func(listId string) ast.Node {
		return ast.Node{Function: ast.FUNC_IS_IN_LIST, Children: []ast.Node{
			payload("name"), ast.NewNodeCustomListAccess(listId),
		}}
	}

	// read by one committed scoring rule and nothing else, and deleted since
	scoringList := uuid.NewString()
	require.NoError(t, deployment.Repositories.CustomListRepository.CreateCustomList(ctx, marbleExec(deployment),
		models.CreateCustomListInput{OrganizationId: orgId, Name: "scoring only list", Kind: models.CustomListText},
		scoringList))

	// an aggregate which no scenario computes, so that the ruleset needs its own index
	transactionCount := ast.Node{Function: ast.FUNC_AGGREGATOR, NamedChildren: map[string]ast.Node{
		"tableName":  ast.NewNodeConstant("transactions"),
		"fieldName":  ast.NewNodeConstant("value"),
		"aggregator": ast.NewNodeConstant(string(ast.AGGREGATOR_COUNT)),
		"label":      ast.NewNodeConstant("transactions to the user"),
		"filters": {Function: ast.FUNC_LIST, Children: []ast.Node{{
			Function: ast.FUNC_FILTER,
			NamedChildren: map[string]ast.Node{
				"tableName": ast.NewNodeConstant("transactions"),
				"fieldName": ast.NewNodeConstant("counterparty_iban"),
				"operator":  ast.NewNodeConstant(string(ast.FILTER_EQUAL)),
				"value":     payload("email"),
			},
		}}},
	}}

	createRuleset := func(recordType, name string, commit bool, extraRules ...scoringdto.CreateRuleRequest) {

		draft, err := rulesets.CreateRulesetVersion(ctx, recordType, scoringdto.CreateRulesetRequest{
			Name:                   name,
			Description:            "about " + name,
			Thresholds:             []int{10, 20},
			CooldownSeconds:        60,
			ScoringIntervalSeconds: 3600,
			Rules: append([]scoringdto.CreateRuleRequest{
				scoreRule(name+" rule", isInList(lists.active)),
			}, extraRules...),
		})
		require.NoError(t, err)

		if commit {
			editor := uc.NewClientDbIndexEditor()
			indexes, _, err := editor.GetIndexesToCreateForScoringRuleset(ctx, orgId, draft)
			require.NoError(t, err)
			if len(indexes) > 0 {
				require.NoError(t, editor.CreateIndexesBlocking(ctx, orgId, indexes))
			}
			_, err = rulesets.CommitRuleset(ctx, recordType)
			require.NoError(t, err)
		}
	}

	createRuleset("users", "first users scoring", true)
	createRuleset("users", "committed users scoring", true,
		scoreRule("deleted list rule", isInList(scoringList)),
		scoreRule("aggregate rule", ast.Node{Function: ast.FUNC_GREATER, Children: []ast.Node{
			transactionCount, ast.NewNodeConstant(5),
		}}))
	createRuleset("users", "next users scoring", false)
	createRuleset("companies", "companies scoring", false)

	require.NoError(t, deployment.Repositories.CustomListRepository.SoftDeleteCustomList(ctx,
		marbleExec(deployment), scoringList))
}

func enrichAiSettings(t *testing.T, deployment usecases.Usecases, orgId uuid.UUID) {
	t.Helper()

	_, err := deployment.Repositories.MarbleDbRepository.PutAiSetting(context.Background(), marbleExec(deployment), orgId,
		models.UpsertAiSetting{
			KYCEnrichmentSetting: models.KYCEnrichmentSetting{
				Model:              utils.Ptr("sonar"),
				DomainFilter:       []string{"example.com"},
				SearchContextSize:  utils.Ptr(models.PerplexitySearchContextSizeHigh),
				CustomInstructions: utils.Ptr("be brief"),
				Enabled:            true,
			},
			CaseReviewSetting: models.CaseReviewSetting{
				Language:                        "fr",
				Structure:                       utils.Ptr("facts then conclusion"),
				OrgDescription:                  utils.Ptr("a payment company"),
				AdditionalCaseReviewInstruction: utils.Ptr("mention the merchant"),
			},
		})
	require.NoError(t, err)
}

func payload(field string) ast.Node {
	return ast.Node{Function: ast.FUNC_PAYLOAD, Children: []ast.Node{ast.NewNodeConstant(field)}}
}

func valueAbove(n int) ast.Node {
	return ast.Node{Function: ast.FUNC_GREATER, Children: []ast.Node{payload("value"), ast.NewNodeConstant(n)}}
}

func screeningFilters() *models.ScreeningConfigFilters {
	return &models.ScreeningConfigFilters{
		Sanctions: &models.ScreeningConfigFilter{
			Enabled: true, Datasets: []string{"eu_fsf"}, Topics: map[string][]string{"sanction": {"sanction.linked"}},
		},
		Peps: &models.ScreeningConfigFilter{Enabled: false, Topics: map[string][]string{"role": {"role.pep"}}},
	}
}

// ---------------------------------------------------------------------------------------------------------
// Snapshots

// The iteration and ruleset an export is about. Other versions are history.
const (
	exportedIteration = `coalesce(s.live_scenario_iteration_id, (select v.id from scenario_iterations v
		where v.scenario_id = s.id and not v.archived order by (v.version is null) desc, v.version desc limit 1))`
	scenarioKey  = `s.name || case when s.deleted_at is null then '' else ' (deleted)' end`
	iterationKey = scenarioKey + ` || case when i.id = ` + exportedIteration + ` then '' else ' (history ' || coalesce('v' || i.version, 'draft') || ')' end ||
		case when i.deleted_at is null then '' else ' (deleted)' end`
	exportedRulesetKey = `r.record_type || case when r.id = (select v.id from scoring_rulesets v
		where v.org_id = r.org_id and v.record_type = r.record_type
		order by (v.status = 'committed') desc, v.version desc limit 1) then '' else ' (history v' || r.version || ')' end`
	deletedSuffix = ` || case when %s.deleted_at is null then '' else ' (deleted)' end`
)

// Each query reads every row of the organization, including what must not be exported, so that the target
// cannot contain more than expected. The exception is soft-deleted pivots: the data model leaves them behind
// when it replaces a pivot, the import included, and the product ignores them. The key identifies a row
// independently of its ids, and tells whether it is deleted.
var orgSnapshotTables = []struct{ name, key, from string }{
	{"organizations", `'org'`, `organizations x where x.id = $1`},
	{"data_model_tables", `x.name`, `data_model_tables x where x.organization_id = $1`},
	{"data_model_fields", `t.name || '.' || x.name || case when x.archived then ' (archived)' else '' end`, `data_model_fields x
		join data_model_tables t on t.id = x.table_id where t.organization_id = $1`},
	{"data_model_links", `(select c.name from data_model_tables c where c.id = x.child_table_id) || '.' || x.name`,
		`data_model_links x where x.organization_id = $1`},
	{"data_model_pivots", `t.name || ':' || coalesce((select f.name from data_model_fields f where f.id = x.field_id), '') ||
		coalesce((select string_agg(c.name || '.' || l.name, '>' order by p.n)
			from unnest(x.path_link_ids) with ordinality p(id, n)
			join data_model_links l on l.id = p.id
			join data_model_tables c on c.id = l.child_table_id), '')`, `data_model_pivots x
		join data_model_tables t on t.id = x.base_table_id where x.organization_id = $1 and x.deleted_at is null`},
	{"data_model_options", `t.name`, `data_model_options x
		join data_model_tables t on t.id = x.table_id where t.organization_id = $1`},
	{"tags", `x.target || '/' || x.name` + fmt.Sprintf(deletedSuffix, "x"), `tags x where x.org_id = $1`},
	{"custom_lists", `x.name` + fmt.Sprintf(deletedSuffix, "x"), `custom_lists x where x.organization_id = $1`},
	{"custom_list_values", `l.name` + fmt.Sprintf(deletedSuffix, "l") + ` || ':' || coalesce(x.value, x.cidr::text)` +
		fmt.Sprintf(deletedSuffix, "x"), `custom_list_values x
		join custom_lists l on l.id = x.custom_list_id where l.organization_id = $1`},
	{"inboxes", `x.name`, `inboxes x where x.organization_id = $1`},
	{"scenarios", `x.name` + fmt.Sprintf(deletedSuffix, "x"), `scenarios x where x.org_id = $1`},
	{"scenario_iterations", iterationKey, `scenario_iterations i join scenarios s on s.id = i.scenario_id,
		lateral (select i.*) x where s.org_id = $1`},
	{"scenario_iteration_rules", iterationKey + ` || '/' || x.name` + fmt.Sprintf(deletedSuffix, "x"), `scenario_iteration_rules x
		join scenario_iterations i on i.id = x.scenario_iteration_id join scenarios s on s.id = i.scenario_id
		where s.org_id = $1`},
	{"screening_configs", iterationKey + ` || '/' || x.name`, `screening_configs x
		join scenario_iterations i on i.id = x.scenario_iteration_id join scenarios s on s.id = i.scenario_id
		where s.org_id = $1`},
	{"scenario_workflow_rules", `s.name || '/' || x.name`, `scenario_workflow_rules x
		join scenarios s on s.id = x.scenario_id where s.org_id = $1`},
	{"scenario_workflow_conditions", `s.name || '/' || r.name || '/' || x.function`, `scenario_workflow_conditions x
		join scenario_workflow_rules r on r.id = x.rule_id join scenarios s on s.id = r.scenario_id where s.org_id = $1`},
	{"scenario_workflow_actions", `s.name || '/' || r.name || '/' || x.action`, `scenario_workflow_actions x
		join scenario_workflow_rules r on r.id = x.rule_id join scenarios s on s.id = r.scenario_id where s.org_id = $1`},
	{"continuous_screening_configs", `x.name`, `continuous_screening_configs x where x.org_id = $1`},
	{"scoring_settings", `'settings'`, `scoring_settings x where x.org_id = $1`},
	{"scoring_rulesets", exportedRulesetKey, `scoring_rulesets r, lateral (select r.*) x where r.org_id = $1`},
	{"scoring_rules", exportedRulesetKey + ` || '/' || x.name`, `scoring_rules x
		join scoring_rulesets r on r.id = x.ruleset_id where r.org_id = $1`},
	{"ai_settings", `x.type`, `ai_settings x where x.org_id = $1`},
}

// ignoredColumns lists the columns that legitimately differ between an organization and its copy.
// A new column is compared unless it is added here with the reason.
var ignoredColumns = map[string]string{
	"id":         "generated",
	"created_at": "timestamp of the copy",
	"updated_at": "timestamp of the copy",
	"deleted_at": "timestamp of the copy; whether a row is deleted is part of its key",

	"scenario_iterations.version_note": "history of the source organization",
	"scenario_iterations.committed_at": "date of the import",
	"scenario_iterations.committed_by": "user who imported",

	"organizations.name":                   "chosen at import",
	"organizations.public_id":              "generated",
	"organizations.tenant_id":              "belongs to the deployment",
	"organizations.ai_case_review_enabled": "not used by the code",
	"organizations.allowed_networks":       "an IP allowlist copied to a new organization could lock its admins out",
}

// Source rows that the export must leave out.
var notExported = map[string]func(key string) bool{
	"tags": func(key string) bool { return strings.HasSuffix(key, "(deleted)") },
	"custom_lists": func(key string) bool {
		return key == unusedListName+" (deleted)"
	},
	"custom_list_values": func(key string) bool {
		// the values of the unused list, and the values removed from any list
		return strings.HasPrefix(key, unusedListName+" (deleted):") || strings.HasSuffix(key, " (deleted)")
	},
	"data_model_fields": func(key string) bool { return strings.HasSuffix(key, " (archived)") },
	"inboxes":           func(key string) bool { return key == abandonedInbox },
	"scenario_iterations": func(key string) bool {
		return strings.Contains(key, " (history ")
	},
	"scenario_iteration_rules":     func(key string) bool { return strings.Contains(key, " (history ") },
	"screening_configs":            func(key string) bool { return strings.Contains(key, " (history ") },
	"continuous_screening_configs": func(key string) bool { return key == disabledCsConfig },
	"scoring_rulesets":             func(key string) bool { return strings.Contains(key, " (history ") },
	"scoring_rules":                func(key string) bool { return strings.Contains(key, " (history ") },
}

type orgSnapshot struct {
	// table -> row key -> column -> JSON value, ids replaced by the key of the row they point to
	rows map[string]map[string]map[string]string
	// every id of the organization
	ids map[string]bool
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// snapshotOrg reads the whole configuration of an organization. otherOrgIds are the ids of the source
// organization when reading its copy: none of them may appear there.
func snapshotOrg(t *testing.T, orgId uuid.UUID, otherOrgIds map[string]bool) orgSnapshot {
	t.Helper()

	snapshot := orgSnapshot{
		rows: map[string]map[string]map[string]string{},
		ids:  map[string]bool{orgId.String(): true},
	}
	labels := map[string]string{orgId.String(): "<org>"}
	raw := map[string]map[string]map[string]any{}

	for _, table := range orgSnapshotTables {
		rows, err := pgPool.Query(context.Background(),
			fmt.Sprintf("select %s, to_jsonb(x) from %s", table.key, table.from), orgId)
		require.NoError(t, err, table.name)

		raw[table.name] = map[string]map[string]any{}
		for rows.Next() {
			var key string
			var encoded []byte
			require.NoError(t, rows.Scan(&key, &encoded))
			columns := map[string]any{}
			require.NoError(t, json.Unmarshal(encoded, &columns))
			require.NotContains(t, raw[table.name], key, "ambiguous row key in %s", table.name)
			raw[table.name][key] = columns

			for _, column := range []string{"id", "stable_id", "stable_rule_id"} {
				id, ok := columns[column].(string)
				if !ok {
					continue
				}
				snapshot.ids[id] = true
				// a deleted tag gets no label: references to it are references to nothing
				deletedTag := table.name == "tags" && columns["deleted_at"] != nil
				if _, ok := labels[id]; !ok && !deletedTag {
					// the column is part of the label: a reference to a row id and one to a stable id differ
					labels[id] = "<" + table.name + "." + column + ":" + key + ">"
				}
			}
		}
		require.NoError(t, rows.Err(), table.name)
	}

	label := func(value string) string {
		return uuidPattern.ReplaceAllStringFunc(value, func(id string) string {
			// checked first: the copy must not even reuse an id of the source for its own rows
			switch l, ok := labels[id]; {
			case otherOrgIds[id]:
				return "<ID OF THE SOURCE ORGANIZATION " + id + ">"
			case ok:
				return l
			default:
				return "<UNKNOWN ID>"
			}
		})
	}

	// A tag filter naming a tag that does not exist matches nothing, whatever the id. An id copied from
	// the source organization is still reported.
	matchNothing := func(id string) string {
		if _, live := labels[id]; live || otherOrgIds[id] {
			return id
		}
		return "<matches nothing>"
	}

	for table, rows := range raw {
		snapshot.rows[table] = map[string]map[string]string{}
		for key, columns := range rows {
			snapshot.rows[table][key] = map[string]string{}
			for column, value := range columns {
				if ignoredColumns[column] != "" || ignoredColumns[table+"."+column] != "" {
					continue
				}
				mapTagFilters(value, matchNothing)
				snapshot.rows[table][key][column] = label(encodeColumn(t, value))
			}
		}
	}

	return snapshot
}

// encodeColumn serializes a column with sorted keys and without escaping the "<" of the labels.
func encodeColumn(t *testing.T, value any) string {
	t.Helper()

	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(value))

	return strings.TrimSuffix(out.String(), "\n")
}

// mapTagFilters rewrites the tag ids of the RecordHasTags nodes of a rule AST.
func mapTagFilters(value any, f func(string) string) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			mapTagFilters(item, f)
		}
	case map[string]any:
		if v["name"] == "RecordHasTags" {
			children, _ := v["named_children"].(map[string]any)
			node, _ := children["config"].(map[string]any)
			config, _ := node["constant"].(map[string]any)
			filters, _ := config["topicFilters"].([]any)
			for i, filter := range filters {
				if id, ok := filter.(string); ok {
					filters[i] = f(id)
				}
			}
		}
		for _, item := range v {
			mapTagFilters(item, f)
		}
	}
}

// expectedAfterImport turns the snapshot of the source into what its copy must look like.
func expectedAfterImport(t *testing.T, source orgSnapshot) orgSnapshot {
	t.Helper()

	for table, excluded := range notExported {
		maps.DeleteFunc(source.rows[table], func(key string, _ map[string]string) bool { return excluded(key) })
	}

	// versions restart: a live scenario gets version 1, a draft has none
	for name, iteration := range source.rows["scenario_iterations"] {
		if source.rows["scenarios"][name]["live_scenario_iteration_id"] == "null" {
			iteration["version"] = "null"
		} else {
			iteration["version"] = "1"
		}
	}
	for _, ruleset := range source.rows["scoring_rulesets"] {
		ruleset["version"] = "1"
	}

	// deleted fields are dropped from the data model options
	for _, options := range source.rows["data_model_options"] {
		for _, column := range []string{"displayed_fields", "field_order"} {
			var fields []any
			require.NoError(t, json.Unmarshal([]byte(options[column]), &fields))
			options[column] = encodeColumn(t, slices.DeleteFunc(fields, func(field any) bool {
				return strings.HasSuffix(fmt.Sprint(field), " (archived)>")
			}))
		}
	}

	// deleted tags are dropped from workflow actions (they are labelled as unknown ids in the source)
	for _, action := range source.rows["scenario_workflow_actions"] {
		var params map[string]any
		require.NoError(t, json.Unmarshal([]byte(action["params"]), &params))
		if tags, ok := params["tags_to_add"].([]any); ok {
			params["tags_to_add"] = slices.DeleteFunc(tags, func(tag any) bool { return tag == "<UNKNOWN ID>" })
			action["params"] = encodeColumn(t, params)
		}
	}

	return source
}

func compareRows(t *testing.T, table string, expected, actual map[string]map[string]string) {
	t.Helper()

	assert.NotEmpty(t, expected, "nothing to compare in %s", table)

	for _, row := range slices.Sorted(maps.Keys(expected)) {
		imported, ok := actual[row]
		if !ok {
			t.Errorf("%s: row %q was not imported", table, row)
			continue
		}
		for _, column := range slices.Sorted(maps.Keys(expected[row])) {
			if expected[row][column] != imported[column] {
				t.Errorf("%s: row %q, column %s\n  source:   %s\n  imported: %s",
					table, row, column, expected[row][column], imported[column])
			}
		}
	}
	for _, row := range slices.Sorted(maps.Keys(actual)) {
		if _, ok := expected[row]; !ok {
			t.Errorf("%s: unexpected row %q in the imported organization", table, row)
		}
	}
}

// unicityByField returns the unicity of every field. An index still being built counts as unique: the
// target ones are created asynchronously.
func unicityByField(dataModel dto.ImportDataModel) map[string]string {
	out := map[string]string{}
	for _, table := range dataModel.Tables {
		for name, field := range table.Fields {
			switch models.UnicityConstraintFromString(field.UnicityConstraint) {
			case models.ActiveUniqueConstraint, models.PendingUniqueConstraint:
				out[table.Name+"."+name] = "unique"
			default:
				out[table.Name+"."+name] = "not unique"
			}
		}
	}
	return out
}

func linkTypesByName(dataModel dto.ImportDataModel) map[string]string {
	out := map[string]string{}
	for _, link := range dataModel.Links {
		out[link.Name] = link.LinkType
	}
	return out
}

// linkEndpoints describes every link by the names of what it joins.
func linkEndpoints(dataModel dto.ImportDataModel) []string {
	names := dataModelNames(dataModel)

	return pure_utils.Map(dataModel.Links, func(link dto.LinkToSingle) string {
		return link.Name + ": " + names[link.ChildFieldId] + " -> " + names[link.ParentFieldId]
	})
}

// explicitNavigationOptions returns the navigation options that no link implies. Each link implies one, on
// its child field ordered by the ordering field of the child table, whose index is created by a background
// task that the harness does not run: whether those exist yet is not deterministic. The other ones are
// created synchronously, by the fixture as by the import.
func explicitNavigationOptions(dataModel dto.ImportDataModel) []string {
	names := dataModelNames(dataModel)

	implied := map[string]bool{}
	for _, link := range dataModel.Links {
		for _, table := range dataModel.Tables {
			if table.ID == link.ChildTableId {
				ordering := table.Fields[cmp.Or(table.PrimaryOrderingField, "updated_at")]
				implied[link.ChildFieldId+ordering.ID] = true
			}
		}
	}

	var out []string
	for _, options := range dataModel.NavigationOptions {
		for _, option := range options {
			if implied[option.FilterFieldId+option.OrderingFieldId] {
				continue
			}
			out = append(out, fmt.Sprintf("%s -> %s by %s", names[option.SourceFieldId],
				names[option.FilterFieldId], strings.TrimPrefix(names[option.OrderingFieldId],
					strings.Split(names[option.FilterFieldId], ".")[0]+".")))
		}
	}

	return out
}

// dataModelNames maps field ids to "table.field".
func dataModelNames(dataModel dto.ImportDataModel) map[string]string {
	out := map[string]string{}
	for _, table := range dataModel.Tables {
		for name, field := range table.Fields {
			out[field.ID] = table.Name + "." + name
		}
	}
	return out
}

func rowsOfScenario(rows map[string]map[string]string, scenario string) map[string]map[string]string {
	out := maps.Clone(rows)
	maps.DeleteFunc(out, func(key string, _ map[string]string) bool { return !strings.HasPrefix(key, scenario+"/") })
	return out
}

// ---------------------------------------------------------------------------------------------------------
// Small helpers

func marbleExec(deployment usecases.Usecases) repositories.Executor {
	uc := generateUsecaseWithCredForMarbleAdmin(deployment)
	return uc.NewExecutorFactory().NewExecutor()
}

func marshal(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

func execSql(t *testing.T, sql string, args ...any) {
	t.Helper()
	tag, err := pgPool.Exec(context.Background(), sql, args...)
	require.NoError(t, err, sql)
	require.NotZero(t, tag.RowsAffected(), "no row changed by: %s", sql)
}

func queryStrings(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	rows, err := pgPool.Query(context.Background(), sql, args...)
	require.NoError(t, err, sql)
	defer rows.Close()

	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s), sql)
		out = append(out, s)
	}
	require.NoError(t, rows.Err(), sql)

	return out
}

func queryString(t *testing.T, sql string, args ...any) string {
	t.Helper()
	out := queryStrings(t, sql, args...)
	require.Len(t, out, 1, sql)
	return out[0]
}

func tableId(t *testing.T, orgId uuid.UUID, table string) string {
	t.Helper()
	return queryString(t, `select id::text from data_model_tables where organization_id = $1 and name = $2`, orgId, table)
}

func fieldId(t *testing.T, orgId uuid.UUID, table, field string) string {
	t.Helper()
	return queryString(t, `select id::text from data_model_fields where table_id = $1 and name = $2`,
		tableId(t, orgId, table), field)
}

func liveIterationId(t *testing.T, orgId uuid.UUID, scenario string) string {
	t.Helper()
	return queryString(t, `select live_scenario_iteration_id::text from scenarios where org_id = $1 and name = $2`,
		orgId, scenario)
}
