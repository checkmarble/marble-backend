package api

import (
	"net"
	"net/http"

	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
)

func handleGetOrganizations(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		usecase := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		organizations, err := usecase.GetOrganizations(ctx)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"organizations": pure_utils.Map(organizations, dto.AdaptOrganizationDto),
		})
	}
}

func handleMyOrganizations(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		creds, found := utils.CredentialsFromCtx(ctx)
		if !found || creds.ActorIdentity.UserId == "" {
			c.Status(http.StatusUnauthorized)
			return
		}
		exec, err := uc.Repositories.ExecutorGetter.GetExecutor(ctx, models.DATABASE_SCHEMA_TYPE_MARBLE, nil)
		if presentError(ctx, c, err) {
			return
		}
		organizations, err := uc.Repositories.MarbleDbRepository.ListOrganizationsForUser(ctx, exec, string(creds.ActorIdentity.UserId))
		if presentError(ctx, c, err) {
			return
		}
		if creds.AuthTenantId != uuid.Nil {
			tenantOrganizations := make([]models.OrganizationMembership, 0, len(organizations))
			for _, membership := range organizations {
				if membership.Organization.TenantId == creds.AuthTenantId {
					tenantOrganizations = append(tenantOrganizations, membership)
				}
			}
			organizations = tenantOrganizations
		}
		c.JSON(http.StatusOK, gin.H{"organizations": pure_utils.Map(organizations, func(membership models.OrganizationMembership) gin.H {
			return gin.H{
				"id":          membership.Organization.Id,
				"name":        membership.Organization.Name,
				"environment": membership.Organization.Environment.String(),
				"roles":       pure_utils.Map(membership.Roles, func(role models.Role) string { return role.String() }),
			}
		})})
	}
}

func handlePostOrganization(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		var data dto.CreateOrganizationBodyDto
		if err := c.ShouldBindJSON(&data); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		input, err := dto.AdaptCreateOrganizationInput(data)
		if presentError(ctx, c, err) {
			return
		}
		usecase := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		organization, err := usecase.CreateOrganization(ctx, input)
		if presentError(ctx, c, err) {
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"organization": dto.AdaptOrganizationDto(organization),
		})
	}
}

func handleGetOrganization(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationID := c.Param("organization_id")
		orgId, err := uuid.Parse(organizationID)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		organization, err := usecase.GetOrganization(ctx, orgId)

		if presentError(ctx, c, err) {
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"organization": dto.AdaptOrganizationDto(organization),
		})
	}
}

func handlePatchOrganization(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationIdStr := c.Param("organization_id")
		var data dto.UpdateOrganizationBodyDto
		if err := c.ShouldBindJSON(&data); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		orgId, err := uuid.Parse(organizationIdStr)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		input, err := dto.AdaptUpdateOrganizationInput(data)
		if presentError(ctx, c, err) {
			return
		}
		organization, err := usecase.UpdateOrganization(ctx, orgId, input)

		if presentError(ctx, c, err) {
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"organization": dto.AdaptOrganizationDto(organization),
		})
	}
}

func handleDeleteOrganization(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationIdStr := c.Param("organization_id")
		orgId, err := uuid.Parse(organizationIdStr)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		usecase := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		err = usecase.DeleteOrganization(ctx, orgId)
		if presentError(ctx, c, err) {
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func handleListOrganizationIndexes(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		organizationId, err := uuid.Parse(c.Param("organization_id"))
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewOrganizationIndexesUsecase()
		indexes, err := usecase.ListIndexes(ctx, organizationId)
		if presentError(ctx, c, err) {
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"indexes": pure_utils.Map(indexes, dto.AdaptClientDbIndexDto),
		})
	}
}

func handleGetOrganizationFeatureAccess(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		creds, found := utils.CredentialsFromCtx(ctx)
		if !found {
			presentError(ctx, c, errors.Errorf("no credentials in context"))
			return
		}

		organizationIdFromPathStr := c.Param("organization_id")
		organizationIdFromQueryStr := c.Query("organization_id")
		var organizationIdFromPath uuid.UUID
		var organizationIdFromQuery uuid.UUID
		var err error
		if organizationIdFromPathStr != "" {
			organizationIdFromPath, err = uuid.Parse(organizationIdFromPathStr)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
		}
		if organizationIdFromQueryStr != "" {
			organizationIdFromQuery, err = uuid.Parse(organizationIdFromQueryStr)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
		}

		orgId := creds.OrganizationId
		if orgId == uuid.Nil && organizationIdFromQuery != uuid.Nil {
			orgId = organizationIdFromQuery
		} else if orgId == uuid.Nil && organizationIdFromPath != uuid.Nil {
			orgId = organizationIdFromPath
		}
		if orgId == uuid.Nil {
			c.Status(http.StatusBadRequest)
			return
		}

		var userId *models.UserId
		if creds.ActorIdentity.UserId != "" {
			userId = &creds.ActorIdentity.UserId
		}

		usecase := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		featureAccess, err := usecase.GetOrganizationFeatureAccess(ctx, orgId, userId)
		if presentError(ctx, c, err) {
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"feature_access": dto.AdaptOrganizationFeatureAccessDto(featureAccess),
		})
	}
}

func handlePatchOrganizationFeatureAccess(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationIdStr := c.Param("organization_id")
		var organizationId uuid.UUID
		if organizationIdStr != "" {
			var err error
			organizationId, err = uuid.Parse(organizationIdStr)
			if err != nil {
				c.Status(http.StatusBadRequest)
				return
			}
		}
		var data dto.UpdateOrganizationFeatureAccessBodyDto
		if err := c.ShouldBindJSON(&data); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		err := usecase.UpdateOrganizationFeatureAccess(ctx,
			dto.AdaptUpdateOrganizationFeatureAccessInput(data, organizationId))
		if presentError(ctx, c, err) {
			return
		}

		c.Status(http.StatusNoContent)
	}
}

func handleUpdateOrganizationSubnets(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		var subnetUpdate dto.OrganizationSubnetsDto

		if err := c.ShouldBindBodyWithJSON(&subnetUpdate); presentError(ctx, c, err) {
			c.Status(http.StatusBadRequest)
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewOrganizationUseCase()
		subnets, err := uc.UpdateOrganizationSubnets(ctx,
			pure_utils.Map(subnetUpdate.Subnets, func(s dto.SubnetDto) net.IPNet { return s.IPNet }))

		if err != nil && (errors.Is(err, usecases.ErrClientOutsideOfAllowedNetworks) ||
			errors.Is(err, usecases.ErrRealClientIpNotPresent)) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": err.Error(),
			})
			return
		}

		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, pure_utils.Map(subnets, dto.AdaptOrganizationSubnet))
	}
}
