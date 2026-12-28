package usecases

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/idp"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/usecases/tracking"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"

	"github.com/cockroachdb/errors"
)

type UserUseCase struct {
	enforceUserSecurity    security.EnforceSecurityUser
	executorFactory        executor_factory.ExecutorFactory
	transactionFactory     executor_factory.TransactionFactory
	userRepository         repositories.UserRepository
	grantRepository        repositories.GrantRepository
	organizationRepository repositories.OrganizationRepository
	tenantDomainRepository tenantDomainOwnerRepository
	firebaseAdmin          idp.Adminer
	featureAccessReader    OrganizationUsecaseFeatureAccessReader
}

func (usecase *UserUseCase) AddUser(ctx context.Context, createUser models.CreateUser) (models.User, error) {
	// Only marble admins can exist outside of an organization
	if createUser.OrganizationId == uuid.Nil {
		roles := models.RoleNames(createUser.RoleBindings)
		if len(roles) == 0 || slices.ContainsFunc(roles, func(r models.Role) bool { return r != models.MARBLE_ADMIN }) {
			return models.User{}, errors.Wrap(models.BadParameterError,
				"organization_id is required unless the role is MARBLE_ADMIN")
		}
	}

	if len(createUser.RoleBindings) > 0 {
		bindings, err := usecase.resolveUserRoleBindings(ctx, createUser.OrganizationId, createUser.RoleBindings)
		if err != nil {
			return models.User{}, err
		}
		createUser.RoleBindings = bindings
	}

	if err := usecase.enforceUserSecurity.CreateUser(createUser); err != nil {
		return models.User{}, err
	}
	if createUser.OrganizationId != uuid.Nil && models.RequireRolesFeature(createUser.RoleBindings) {
		if err := usecase.checkRolesFeature(ctx, createUser.OrganizationId); err != nil {
			return models.User{}, err
		}
	}

	var org models.Organization
	if createUser.OrganizationId != uuid.Nil {
		var err error
		org, err = usecase.organizationRepository.GetOrganizationById(ctx, usecase.executorFactory.NewExecutor(), createUser.OrganizationId)
		if err != nil {
			return models.User{}, errors.Wrap(err, "GetOrganizationById error")
		}
	}

	createdUser, err := executor_factory.TransactionReturnValue(
		ctx,
		usecase.transactionFactory,
		func(tx repositories.Transaction) (models.User, error) {
			createUser.Email = normalizeEmail(createUser.Email)

			if createUser.OrganizationId != uuid.Nil {
				if err := ensureEmailDomainUsableByTenant(ctx, tx, usecase.tenantDomainRepository,
					createUser.Email, org.TenantId); err != nil {
					return models.User{}, err
				}
			}

			createdUserUuid, err := usecase.userRepository.CreateUser(ctx, tx, createUser)
			if repositories.IsUniqueViolationError(err) {
				return models.User{}, models.ConflictError
			}
			if err != nil {
				return models.User{}, err
			}

			if usecase.firebaseAdmin != nil {
				if err := usecase.firebaseAdmin.CreateUser(ctx, createUser.Email,
					fmt.Sprintf("%s %s", createUser.FirstName, createUser.LastName)); err != nil {
					return models.User{}, errors.Wrap(err, "could not create Firebase user")
				}
			}

			return usecase.userRepository.UserById(ctx, tx, createdUserUuid)
		},
	)
	if err != nil {
		return models.User{}, err
	}
	tracking.Identify(ctx, createdUser.UserId, map[string]interface{}{
		"email":           createdUser.Email,
		"organization_id": createdUser.OrganizationId,
		"first_name":      createdUser.FirstName,
		"last_name":       createdUser.LastName,
	})
	if createdUser.OrganizationId != uuid.Nil {
		tracking.Group(ctx, createdUser.UserId, createdUser.OrganizationId, map[string]any{
			"name": org.Name,
		})
	}
	tracking.TrackEvent(ctx, models.AnalyticsUserCreated, map[string]interface{}{
		"user_id":         createdUser.UserId,
		"email":           createdUser.Email,
		"organization_id": createdUser.OrganizationId,
	})

	return createdUser, nil
}

func (usecase *UserUseCase) UpdateUser(ctx context.Context, updateUser models.UpdateUser) (models.User, error) {
	if updateUser.RoleBindings != nil {
		user, err := usecase.userRepository.UserById(ctx, usecase.executorFactory.NewExecutor(), updateUser.UserId)
		if err != nil {
			return models.User{}, err
		}
		bindings, err := usecase.resolveUserRoleBindings(ctx, user.OrganizationId, *updateUser.RoleBindings)
		if err != nil {
			return models.User{}, err
		}
		updateUser.RoleBindings = &bindings
	}

	updatedUser, err := executor_factory.TransactionReturnValue(
		ctx,
		usecase.transactionFactory,
		func(tx repositories.Transaction) (models.User, error) {
			user, err := usecase.userRepository.UserById(ctx, tx, updateUser.UserId)
			if err != nil {
				return models.User{}, err
			}
			if err := usecase.enforceUserSecurity.UpdateUser(user, updateUser); err != nil {
				return models.User{}, err
			}
			if user.OrganizationId != uuid.Nil && updateUser.RoleBindings != nil &&
				models.RequireRolesFeature(*updateUser.RoleBindings) {
				if err := usecase.checkRolesFeature(ctx, user.OrganizationId); err != nil {
					return models.User{}, err
				}
			}

			if updateUser.Email != nil && *updateUser.Email != user.Email {
				email := normalizeEmail(*updateUser.Email)
				updateUser.Email = &email

				if user.OrganizationId != uuid.Nil {
					org, err := usecase.organizationRepository.GetOrganizationById(ctx, tx, user.OrganizationId)
					if err != nil {
						return models.User{}, errors.Wrap(err, "GetOrganizationById error")
					}
					if err := ensureEmailDomainUsableByTenant(ctx, tx, usecase.tenantDomainRepository,
						email, org.TenantId); err != nil {
						return models.User{}, err
					}
				}
			}

			err = usecase.userRepository.UpdateUser(ctx, tx, updateUser)
			if repositories.IsUniqueViolationError(err) {
				return models.User{}, errors.Wrap(models.ConflictError, "this email address is already used")
			}
			if err != nil {
				return models.User{}, err
			}

			return usecase.userRepository.UserById(ctx, tx, updateUser.UserId)
		},
	)
	if err != nil {
		return models.User{}, err
	}
	tracking.Identify(ctx, updatedUser.UserId, map[string]interface{}{
		"email":           updatedUser.Email,
		"organization_id": updatedUser.OrganizationId,
		"first_name":      updatedUser.FirstName,
		"last_name":       updatedUser.LastName,
	})
	tracking.TrackEvent(ctx, models.AnalyticsUserUpdated, map[string]interface{}{
		"user_id":         updatedUser.UserId,
		"email":           updatedUser.Email,
		"organization_id": updatedUser.OrganizationId,
	})

	return updatedUser, nil
}

func (usecase *UserUseCase) resolveUserRoleBindings(
	ctx context.Context,
	orgId uuid.UUID,
	bindings []models.RoleBinding,
) ([]models.RoleBinding, error) {
	exec := usecase.executorFactory.NewExecutor()
	resolved := append([]models.RoleBinding(nil), bindings...)

	for idx := range resolved {
		binding := &resolved[idx]
		if binding.Role == "" {
			return nil, errors.Wrap(models.BadParameterError, "role binding must reference a role")
		}

		binding.Conditions = binding.Conditions.Normalize()

		if err := checkRoleBindingFeatureFlags(orgId, *binding); err != nil {
			return nil, err
		}

		if err := binding.Conditions.Validate(); err != nil {
			return nil, err
		}

		if !binding.Role.IsCustom() {
			if !slices.Contains(models.GetValidUserRoles(), binding.Role) {
				return nil, errors.Wrap(models.BadParameterError, "invalid native role")
			}
			binding.CustomRoleId = nil
			binding.Permissions = binding.Role.Permissions()
			binding.HiddenSections = binding.Role.HiddenSections()
			continue
		}
		if !binding.Role.IsValidCustom() {
			return nil, errors.Wrap(models.BadParameterError, "invalid custom role slug")
		}

		role, err := usecase.userRepository.GetRoleBySlug(ctx, exec, orgId, binding.Role)
		if err != nil {
			return nil, err
		}
		binding.CustomRoleId = &role.Id
		binding.Permissions = role.Permissions
		binding.HiddenSections = role.HiddenSections
	}

	return resolved, nil
}

func (usecase *UserUseCase) DeleteUser(ctx context.Context, userId, currentUserId string) error {
	if userId == currentUserId {
		return errors.Wrap(models.ForbiddenError, "cannot delete yourself")
	}
	exec := usecase.executorFactory.NewExecutor()
	user, err := usecase.userRepository.UserById(ctx, exec, userId)
	if err != nil {
		return err
	}
	if err := usecase.enforceUserSecurity.DeleteUser(user); err != nil {
		return err
	}
	err = usecase.userRepository.DeleteUser(ctx, exec, models.UserId(userId))
	if err != nil {
		return err
	}
	tracking.TrackEvent(ctx, models.AnalyticsUserDeleted, map[string]interface{}{
		"user_id": userId,
	})

	return nil
}

func (usecase *UserUseCase) ListUsers(ctx context.Context, organisationId *uuid.UUID, withTfa bool) ([]models.User, error) {
	if err := usecase.enforceUserSecurity.ListUsers(organisationId); err != nil {
		return nil, err
	}

	exec := usecase.executorFactory.NewExecutor()
	users, err := usecase.userRepository.ListUsers(ctx, exec, organisationId)
	if err != nil {
		return nil, err
	}

	for _, u := range users {
		if err = usecase.enforceUserSecurity.ReadUser(u); err != nil {
			return nil, err
		}
	}

	if withTfa {
		usecase.enrichWithTfa(ctx, users)
	}

	return users, nil
}

func (usecase *UserUseCase) ListTenantUsers(ctx context.Context, organizationID uuid.UUID, access string) ([]models.OrganizationUserGrant, error) {
	if err := usecase.enforceUserSecurity.ListTenantUsers(organizationID); err != nil {
		return nil, err
	}
	exec := usecase.executorFactory.NewExecutor()
	organization, err := usecase.organizationRepository.GetOrganizationById(ctx, exec, organizationID)
	if err != nil {
		return nil, err
	}

	switch access {
	case "direct":
		return usecase.grantRepository.ListTenantUsersWithDirectOrganizationGrant(ctx, exec, organization.TenantId, organizationID)
	case "missing":
		return usecase.grantRepository.ListTenantUsersWithoutOrganizationAccess(ctx, exec, organization.TenantId, organizationID)
	default:
		return nil, errors.Wrap(models.BadParameterError, "invalid tenant_access")
	}
}

func (usecase *UserUseCase) ListUserGrants(ctx context.Context, userID string) ([]models.Grant, error) {
	if err := usecase.enforceUserSecurity.ListUserGrants(); err != nil {
		return nil, err
	}
	exec := usecase.executorFactory.NewExecutor()
	if _, err := usecase.userRepository.UserById(ctx, exec, userID); err != nil {
		return nil, err
	}
	grantsByUser, err := usecase.grantRepository.ListOrganizationGrantsByUser(ctx, exec, []string{userID})
	if err != nil {
		return nil, err
	}
	return grantsByUser[userID], nil
}

// ListGrantsOfUsers returns the organization grants of the given users, keyed by user id.
func (usecase *UserUseCase) ListGrantsOfUsers(ctx context.Context, users []models.User) (map[string][]models.Grant, error) {
	if err := usecase.enforceUserSecurity.ListUserGrants(); err != nil {
		return nil, err
	}
	userIDs := pure_utils.Map(users, func(user models.User) string { return string(user.UserId) })
	return usecase.grantRepository.ListOrganizationGrantsByUser(ctx, usecase.executorFactory.NewExecutor(), userIDs)
}

// ReplaceOrganizationGrant replaces the role bindings of a user in an
// organization of its tenant, which may not be its home organization. An empty
// list of bindings removes the user's access to the organization.
func (usecase *UserUseCase) ReplaceOrganizationGrant(
	ctx context.Context,
	userID string,
	tenantID, organizationID uuid.UUID,
	bindings []models.RoleBinding,
) error {
	resolved, err := usecase.resolveOrganizationRoleBindings(ctx, organizationID, bindings)
	if err != nil {
		return err
	}

	return usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		targetOrganization, err := usecase.organizationRepository.GetOrganizationById(ctx, tx, organizationID)
		if err != nil {
			return err
		}
		if targetOrganization.TenantId != tenantID {
			return errors.Wrap(models.NotFoundError, "organization does not belong to tenant")
		}
		user, err := usecase.userRepository.UserById(ctx, tx, userID)
		if err != nil {
			return err
		}
		if err := usecase.enforceUserSecurity.ManageOrganizationGrant(organizationID, user); err != nil {
			return err
		}
		if models.RequireRolesFeature(resolved) {
			if err := usecase.checkRolesFeature(ctx, organizationID); err != nil {
				return err
			}
		}
		if err := usecase.ensureUserBelongsToOrganizationTenant(ctx, tx, user, targetOrganization); err != nil {
			return err
		}

		current, err := usecase.userRepository.ListUserOrganizationRoleBindings(ctx, tx, organizationID, userID)
		if err != nil {
			return err
		}
		if err := usecase.enforceUserSecurity.GrantOrganizationRoleBindings(current, resolved); err != nil {
			return err
		}

		return usecase.userRepository.ReplaceUserOrganizationRoleBindings(ctx, tx, organizationID, userID, resolved)
	})
}

// RevokeOrganizationGrant removes all role bindings of a user in an
// organization of its tenant.
func (usecase *UserUseCase) RevokeOrganizationGrant(ctx context.Context, userID string, tenantID, organizationID uuid.UUID) error {
	return usecase.ReplaceOrganizationGrant(ctx, userID, tenantID, organizationID, []models.RoleBinding{})
}

// resolveOrganizationRoleBindings resolves bindings for an organization a user
// may not belong to, where platform roles cannot be bound.
func (usecase *UserUseCase) resolveOrganizationRoleBindings(
	ctx context.Context,
	organizationID uuid.UUID,
	bindings []models.RoleBinding,
) ([]models.RoleBinding, error) {
	resolved, err := usecase.resolveUserRoleBindings(ctx, organizationID, bindings)
	if err != nil {
		return nil, err
	}

	for _, binding := range resolved {
		if !binding.Role.IsCustom() && !slices.Contains(models.GetValidOrganizationGrantRoles(), binding.Role) {
			return nil, errors.Wrapf(models.BadParameterError, "role %s cannot be granted in an organization", binding.Role)
		}
	}

	return resolved, nil
}

func (usecase *UserUseCase) ensureUserBelongsToOrganizationTenant(ctx context.Context, exec repositories.Executor, user models.User, targetOrganization models.Organization) error {
	// Marble admins do not belong to a tenant.
	if slices.Contains(models.RoleNames(user.RoleBindings), models.MARBLE_ADMIN) {
		return nil
	}
	if user.OrganizationId == uuid.Nil {
		return errors.Wrap(models.NotFoundError, "user has no organization")
	}
	homeOrganization, err := usecase.organizationRepository.GetOrganizationById(ctx, exec, user.OrganizationId)
	if err != nil {
		return err
	}
	if homeOrganization.TenantId != targetOrganization.TenantId {
		return errors.Wrap(models.NotFoundError, "user does not belong to organization tenant")
	}
	return nil
}

// enrichWithTfa populates the TfaEnabled field on each user from the identity
// provider. It is a no-op when no Firebase admin client is configured (e.g.
// OIDC deployments), where MFA enrollment is not tracked here. A provider
// failure is logged and leaves TfaEnabled nil rather than failing the listing.
func (usecase *UserUseCase) enrichWithTfa(ctx context.Context, users []models.User) {
	if usecase.firebaseAdmin == nil {
		return
	}

	enrollment, err := usecase.firebaseAdmin.ListMfaEnrollment(ctx, pure_utils.Map(users, func(u models.User) string { return u.Email }))
	if err != nil {
		utils.LoggerFromContext(ctx).WarnContext(ctx,
			"could not fetch MFA enrollment from identity provider, omitting tfa_enabled",
			"error", err.Error())
		return
	}

	for i := range users {
		enabled, found := enrollment[strings.ToLower(users[i].Email)]
		if found {
			users[i].TfaEnabled = &enabled
		}
	}
}

func (usecase *UserUseCase) GetUser(ctx context.Context, userID string) (models.User, error) {
	user, err := usecase.userRepository.UserById(ctx, usecase.executorFactory.NewExecutor(), userID)
	if err != nil {
		return models.User{}, err
	}

	if err := usecase.enforceUserSecurity.ReadUser(user); err != nil {
		return models.User{}, err
	}

	return user, nil
}

func (usecase *UserUseCase) GetUserByEmail(ctx context.Context, email string) (models.User, error) {
	user, err := usecase.userRepository.UserByEmail(ctx, usecase.executorFactory.NewExecutor(), email)
	if err != nil {
		return models.User{}, err
	}
	if user == nil {
		return models.User{}, errors.Wrap(models.NotFoundError, "no user found with this email")
	}

	if err := usecase.enforceUserSecurity.ReadUser(*user); err != nil {
		return models.User{}, err
	}

	return *user, nil
}

func (usecase *UserUseCase) checkRolesFeature(ctx context.Context, orgId uuid.UUID) error {
	features, err := usecase.featureAccessReader.GetOrganizationFeatureAccess(ctx, orgId, nil)
	if err != nil {
		return errors.Wrap(err, "could not check feature access")
	}

	if !features.Roles.IsAllowed() {
		return errors.Wrap(models.ForbiddenError, "user roles feature is not allowed")
	}

	return nil
}

func (usecase *UserUseCase) GetRoles(ctx context.Context) ([]models.RbacRole, error) {
	if err := usecase.enforceUserSecurity.ReadOrganization(usecase.enforceUserSecurity.OrgId()); err != nil {
		return nil, err
	}

	roles, err := usecase.userRepository.ListRoles(
		ctx,
		usecase.executorFactory.NewExecutor(),
		usecase.enforceUserSecurity.OrgId())
	if err != nil {
		return nil, err
	}

	return roles, nil
}

func (usecase *UserUseCase) CreateRole(ctx context.Context, slug, name string) (models.RbacRole, error) {
	if err := usecase.enforceUserSecurity.ManageRoles(); err != nil {
		return models.RbacRole{}, err
	}
	if err := usecase.checkRolesFeature(ctx, usecase.enforceUserSecurity.OrgId()); err != nil {
		return models.RbacRole{}, err
	}

	if !models.Role(slug).IsValidCustom() {
		return models.RbacRole{}, errors.Wrap(models.BadParameterError, "invalid custom role slug")
	}

	name = strings.TrimSpace(name)

	if name == "" {
		return models.RbacRole{}, errors.Wrap(models.BadParameterError, "custom role name cannot be empty")
	}

	role, err := usecase.userRepository.CreateRole(
		ctx,
		usecase.executorFactory.NewExecutor(),
		usecase.enforceUserSecurity.OrgId(),
		slug,
		name)
	if err != nil {
		if repositories.IsUniqueViolationError(err) {
			return models.RbacRole{}, errors.Wrap(models.ConflictError, "role already exists")
		}

		return models.RbacRole{}, err
	}

	return role, nil
}

func (usecase *UserUseCase) UpdateRolePermissions(ctx context.Context, slug models.Role, permissions []models.Permission) (models.RbacRole, error) {
	if err := usecase.enforceUserSecurity.ManageRoles(); err != nil {
		return models.RbacRole{}, err
	}
	if err := usecase.checkRolesFeature(ctx, usecase.enforceUserSecurity.OrgId()); err != nil {
		return models.RbacRole{}, err
	}
	if !slug.IsValidCustom() {
		return models.RbacRole{}, errors.Wrap(models.BadParameterError, "invalid custom role slug")
	}

	seen := make(map[models.Permission]struct{}, len(permissions))

	for _, permission := range permissions {
		if permission.IsPlatform() {
			return models.RbacRole{}, errors.Wrap(models.BadParameterError,
				"platform permission "+string(permission)+" cannot be granted through custom roles")
		}
		if !slices.Contains(models.ValidPermissions, permission) {
			return models.RbacRole{}, errors.Wrap(models.BadParameterError, "invalid permission "+string(permission))
		}
		if _, exists := seen[permission]; exists {
			return models.RbacRole{}, errors.Wrap(models.BadParameterError, "duplicate permission "+string(permission))
		}

		seen[permission] = struct{}{}
	}

	orgId := usecase.enforceUserSecurity.OrgId()

	// The role is locked so that the permissions considered as already held by
	// the role cannot be revoked concurrently, which would let them be granted
	// back by someone not holding them.
	return executor_factory.TransactionReturnValue(ctx, usecase.transactionFactory, func(tx repositories.Transaction) (models.RbacRole, error) {
		current, err := usecase.userRepository.GetRoleBySlugForUpdate(ctx, tx, orgId, slug)
		if err != nil {
			return models.RbacRole{}, err
		}

		added := make([]models.Permission, 0, len(permissions))

		for _, permission := range permissions {
			if !slices.Contains(current.Permissions, permission) {
				added = append(added, permission)
			}
		}

		// Permissions can only be added to a custom role by principals holding
		// them. Those the role already has are left alone, so that a role can be
		// edited by someone not holding all of its permissions.
		if err := usecase.enforceUserSecurity.Permissions(added); err != nil {
			return models.RbacRole{}, errors.Wrap(err, "custom roles can only grant permissions you hold")
		}

		if err := usecase.userRepository.UpdateRolePermissions(ctx, tx, orgId, slug, permissions); err != nil {
			return models.RbacRole{}, err
		}

		return usecase.userRepository.GetRoleBySlug(ctx, tx, orgId, slug)
	})
}

func (usecase *UserUseCase) DeleteRole(ctx context.Context, slug models.Role) error {
	if err := usecase.enforceUserSecurity.ManageRoles(); err != nil {
		return err
	}
	if err := usecase.checkRolesFeature(ctx, usecase.enforceUserSecurity.OrgId()); err != nil {
		return err
	}
	if !slug.IsValidCustom() {
		return errors.Wrap(models.BadParameterError, "invalid custom role slug")
	}

	orgId := usecase.enforceUserSecurity.OrgId()

	role, err := usecase.userRepository.GetRoleBySlug(ctx, usecase.executorFactory.NewExecutor(), orgId, slug)
	if err != nil {
		return err
	}

	err = usecase.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		return usecase.userRepository.DeleteRole(ctx, tx, orgId, role.Id)
	})
	if repositories.IsForeignKeyViolationError(err) {
		return errors.Wrap(models.ConflictError, "role is still bound to principals")
	}

	return err
}

func (usecase *UserUseCase) UpdateRoleSections(ctx context.Context, slug models.Role, sections map[models.AppSection]bool) (models.RbacRole, error) {
	if err := usecase.enforceUserSecurity.ManageRoles(); err != nil {
		return models.RbacRole{}, err
	}
	if err := usecase.checkRolesFeature(ctx, usecase.enforceUserSecurity.OrgId()); err != nil {
		return models.RbacRole{}, err
	}
	if !slug.IsValidCustom() {
		return models.RbacRole{}, errors.Wrap(models.BadParameterError, "invalid custom role slug")
	}

	for section := range sections {
		if !section.IsValid() {
			return models.RbacRole{}, errors.Wrap(models.BadParameterError, "invalid section "+string(section))
		}
	}

	hidden := make([]models.AppSection, 0, len(sections))

	for _, section := range models.AppSections() {
		if visible, exists := sections[section]; exists && !visible {
			hidden = append(hidden, section)
		}
	}

	exec := usecase.executorFactory.NewExecutor()
	orgId := usecase.enforceUserSecurity.OrgId()

	if err := usecase.userRepository.UpdateRoleHiddenSections(ctx, exec, orgId, slug, hidden); err != nil {
		return models.RbacRole{}, errors.Wrapf(err, "could not update sections of role %s", slug)
	}

	return usecase.userRepository.GetRoleBySlug(ctx, exec, orgId, slug)
}
