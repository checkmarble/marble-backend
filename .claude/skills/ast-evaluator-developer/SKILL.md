---
name: ast-evaluator-developer
description: Use when adding or changing an AST function, operator, aggregator or filter operator, an evaluator in usecases/ast_eval, scenario validation or publication checks, the scheduled-execution pre-filter, or when a rule, trigger or scoring formula evaluates to null, errors, or behaves differently live, in batch and in dry run.
---

# AST evaluator

Formulas are `ast.Node` trees (`models/ast`), evaluated by `usecases/ast_eval`. The web app's side is the `ast-builder-developer` skill in `marble-frontend`.

## Values and errors

- A failed child stops its parent, and any error forces the return value to nil.
- For a rule, null gives the outcome `error` for that rule only, and so does `ErrDivisionByZero`. Any other error, or a non-boolean, fails the whole decision. For a trigger, null means no decision, silently.
- So check every operand that comes from the payload or the database for nil first, and return `nil, nil`, unless null is what the function tests (`IsEmpty`): the `adaptArgument…` and `promoteArgument…` helpers turn nil into `ErrArgumentRequired`. Don't extend `ExecutionAuthorizedErrors` to tolerate missing data.
- An Int is `int64` from a live payload, `int32` from the client database (the payload included, in batch and scoring), `float64` as a constant in a stored formula, and `int` in dry run and Go literals. Never use a type switch: try `promoteArgumentToInt64` on the operands, then `promoteArgumentToFloat64`, as `Equal` does. The first refuses `float64`, so every constant; the second rounds integers above 2^53. Strings go through `adaptArgumentToString`, which normalizes Unicode.

## Adding a function

1. `models/ast/ast_function.go`: the constant and its `FuncAttributesMap` entry. `AstName` and argument names are the stored format of every formula: unique, and never renamed without an alias in `AdaptASTNode`. If it queries a database, set `Cacheable: true` and a `Cost` (30 for a lookup, 50 for an aggregate), so that `And`/`Or` try cheaper siblings first.
2. Evaluator in `usecases/ast_eval/evaluate/`, registered in `NewAstEvaluationEnvironment` if it is pure, else in `AstEvaluationEnvironmentFactory` (`usecases/usecases.go`). No test notices a missing registration.
3. Dry run: validation evaluates the formula on every edit. If the evaluator queries a database, take `params.DatabaseAccessReturnFakeValue`; when set, still check tables, fields and links against the data model, then return a fake of the real type without reading. Copy `evaluate_entity_annotation_check.go`.
4. An ID in a formula is user input: before the dry-run return, load the entity and call `EnforceSecurity.ReadOrganization` (`evaluate_custom_list_values.go`). `Permission` always fails there, since these credentials have no role.
5. Scheduled executions pre-select objects in SQL from the direct children of the trigger's root `And` (`usecases/worker_jobs/batch_filtering.go`, then `models.Filter.ToSql`). An operator `ToSql` does not know is ignored, which is safe. One it knows must select at least every row the evaluator accepts, or objects are skipped and the run still succeeds. If your function has only named arguments, make `filterFromComparisonNode` handle a node without children.
6. If it names a table, field or link inside a constant or a config argument: a case in both `isRefUsedInAst` and `isLinkUsedInAst` (`usecases/data_model_destroy_usecase.go`), or a field used by a live rule can be deleted. If it holds an entity's UUID: `adaptAstNodeIds` (`usecases/org_import_usecase.go`), or imported organizations get rules that never match.
7. If it returns a large list: `isReturnValueOmitted` (`models/ast/node_evaluation_dto.go`), or the list is stored with every rule execution.
8. A new `Err…` in `models/ast/evaluation_errors.go` needs its entry in `evaluationErrorDtoMap`, and the web app must know the code first: it shows an empty message for one it does not know.
9. Tests: `int64`, `int32` and `float64` operands (not just Go's `int`), a null operand, and the function as a direct child of the trigger's `And`.
10. Tell the user what the web app needs: the editable node, its menu entry and its labels. Without them no author can pick the function.

## Filter operator or aggregator

- Filter operator: grep `FILTER_IS_MULTIPLE_OF` for the touch points. Two fail late: `addConditionForOperator` (`repositories/ingested_data_read_repository.go`), which dry run never reaches, so that a missing case publishes and then fails decisions; and `aggregationNodeToQueryFamily` (`usecases/indexes/aggregate_query.go`), where a missing case leaves the aggregate without an index. An operator without a value also goes in `FilterOperator.IsUnary`.
- Aggregator: `ValidTypesForAggregator`, `defaultValueForAggregator`, `DryRunQueryAggregatedValue`, and a case in `createQueryAggregated`.

## Validation and publication

- Commit and publish are blocked only by what `ScenarioValidationToError` (`usecases/scenarios/scenario_validation.go`) appends by hand. For a new formula on an iteration, append both its `.Errors` and its `FlattenErrors()`, or the builder shows the error and the iteration publishes anyway.
- Workflow formulas are validated in `usecases/workflows_usecase.go`, not there.
- Only decisions share an evaluation cache, and only triggers, rules and scoring get indexes for their aggregates.

Fast loop: `go test ./models/ast ./usecases/ast_eval/... ./usecases/scenarios ./usecases/worker_jobs ./usecases/indexes ./dto`.
