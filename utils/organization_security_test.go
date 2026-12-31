package utils

import (
	"net"
	"testing"

	"github.com/checkmarble/marble-backend/models"

	"github.com/stretchr/testify/assert"
)

func TestEnforceOrganizationAccess(t *testing.T) {
	orgId := TextToUUID("1234")
	err := EnforceOrganizationAccess(models.Credentials{
		OrganizationId: orgId,
		RoleBindings:   []models.RoleBinding{{OrgId: orgId}},
	}, orgId)
	assert.NoError(t, err)
}

func TestEnforceOrganizationAccess_NoActiveBinding(t *testing.T) {
	orgId := TextToUUID("1234")
	office, err := models.ParseSubnet("10.0.0.0/8")
	assert.NoError(t, err)

	creds := models.Credentials{
		OrganizationId: orgId,
		RoleBindings: []models.RoleBinding{{
			OrgId:      orgId,
			Conditions: models.RoleBindingConditions{Networks: []models.Subnet{office}},
		}},
		RoleBindingBundle: models.RoleBindingBundle{ClientIp: net.ParseIP("192.168.1.1")},
	}

	assert.ErrorIs(t, EnforceOrganizationAccess(creds, orgId), models.ForbiddenError)
	assert.NotErrorIs(t, EnforceOrganizationAccess(creds, orgId), models.OtherOrganizationError)
	assert.NoError(t, EnforceOrganizationMembership(creds, orgId))
	assert.ErrorIs(t, EnforceOrganizationMembership(creds, TextToUUID("other")), models.OtherOrganizationError)
	assert.ErrorIs(t, EnforceOrganizationMembership(models.Credentials{}, orgId), models.ForbiddenError)
}

func TestEnforceOrganizationAccess_EmptyCredential(t *testing.T) {
	orgId := TextToUUID("1234")
	err := EnforceOrganizationAccess(models.Credentials{}, orgId)
	assert.ErrorIs(t, err, models.ForbiddenError)
}

func TestEnforceOrganizationAccess_Fail(t *testing.T) {
	orgId1 := TextToUUID("not 1234")
	orgId2 := TextToUUID("1234")
	err := EnforceOrganizationAccess(models.Credentials{OrganizationId: orgId1}, orgId2)
	assert.ErrorIs(t, err, models.ForbiddenError)
}

func TestEnforceOrganizationAccess_marble_admin_override(t *testing.T) {
	orgId := TextToUUID("1234")
	err := EnforceOrganizationAccess(models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.MARBLE_ADMIN})}, orgId)
	assert.NoError(t, err)
}

func TestEnforceOrganizationAccess_system_override(t *testing.T) {
	orgId := TextToUUID("1234")
	err := EnforceOrganizationAccess(models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.SYSTEM})}, orgId)
	assert.NoError(t, err)
}
