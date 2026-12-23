package security_test

import (
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func Test_ReadInbox(t *testing.T) {
	orgId := utils.TextToUUID("orgId")
	anotherOrgId := utils.TextToUUID("anotherOrgId")

	t.Run("admin", func(t *testing.T) {
		creds := models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN}), OrganizationId: orgId}
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("right org", func(t *testing.T) {
			err := sec.ReadInbox(models.Inbox{OrganizationId: orgId})
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})
		t.Run("wrong org", func(t *testing.T) {
			err := sec.ReadInbox(models.Inbox{OrganizationId: anotherOrgId})
			if err == nil {
				t.Errorf("Expected error, got nil")
			}
		})
	})

	t.Run("Marble admin", func(t *testing.T) {
		creds := models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.MARBLE_ADMIN}), OrganizationId: orgId}
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("right org", func(t *testing.T) {
			err := sec.ReadInbox(models.Inbox{OrganizationId: orgId})
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})
		t.Run("wrong org", func(t *testing.T) {
			err := sec.ReadInbox(models.Inbox{OrganizationId: anotherOrgId})
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})
	})

	t.Run("non admin", func(t *testing.T) {
		actorUserIdString := "00000000-0000-0000-0000-000000000000"
		actorParsedUUID := uuid.MustParse(actorUserIdString)
		specificActorIdentity := models.Identity{UserId: models.UserId(actorUserIdString)}

		creds := models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.BUILDER}), OrganizationId: orgId, ActorIdentity: specificActorIdentity}
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("User is member of the inbox", func(t *testing.T) {
			err := sec.ReadInbox(models.Inbox{
				OrganizationId: orgId,
				InboxUsers:     []models.InboxUser{{UserId: actorParsedUUID}},
			})
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})
		t.Run("User is member of the inbox, in another org", func(t *testing.T) {
			err := sec.ReadInbox(models.Inbox{
				OrganizationId: anotherOrgId,
				InboxUsers:     []models.InboxUser{{UserId: actorParsedUUID}},
			})
			assert.ErrorIs(t, err, models.ForbiddenError)
		})
		t.Run("User is not member of the inbox", func(t *testing.T) {
			err := sec.ReadInbox(models.Inbox{OrganizationId: orgId})
			if err == nil {
				t.Errorf("Expected error, got nil")
			}
		})
	})
}

func Test_CreateInbox(t *testing.T) {
	orgId := utils.TextToUUID("orgId")
	anotherOrgId := utils.TextToUUID("anotherOrgId")
	userId := models.UserId("userId")
	actorIdentity := models.Identity{
		UserId: userId,
	}

	t.Run("admin", func(t *testing.T) {
		creds := models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN}), OrganizationId: orgId}
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("creating an inbox in the same org should succeed", func(t *testing.T) {
			err := sec.CreateInbox(orgId)
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})
		t.Run("creating an inbox in a different org should fail", func(t *testing.T) {
			err := sec.CreateInbox(anotherOrgId)
			if err == nil {
				t.Errorf("Expected error, got nil")
			}
		})
	})

	t.Run("non admin: creating an inbox in the same org should fail", func(t *testing.T) {
		creds := models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.BUILDER}), OrganizationId: orgId, ActorIdentity: actorIdentity}
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		err := sec.CreateInbox(orgId)
		if err == nil {
			t.Errorf("Expected error, got nil")
		}
	})
}

func Test_ReadInboxUser(t *testing.T) {
	orgId := utils.TextToUUID("orgId")
	anotherOrgId := utils.TextToUUID("anotherOrgId")
	userId := models.UserId("userId")
	actorIdentity := models.Identity{
		UserId: userId,
	}

	inboxId1 := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	inboxId2 := uuid.MustParse("00000000-0000-0000-0000-000000000000")

	t.Run("admin", func(t *testing.T) {
		creds := models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN}), OrganizationId: orgId}
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("Should be able to read any inbox user from the org", func(t *testing.T) {
			err := sec.ReadInboxUser(models.InboxUser{InboxId: inboxId1, OrganizationId: orgId}, nil)
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})
		t.Run("Should not be able to read any inbox user from another org", func(t *testing.T) {
			err := sec.ReadInboxUser(models.InboxUser{
				InboxId:        inboxId1,
				OrganizationId: anotherOrgId,
			}, nil)
			if err == nil {
				t.Errorf("Expected error, got nil")
			}
		})
	})

	t.Run("non admin", func(t *testing.T) {
		creds := models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.BUILDER}), OrganizationId: orgId, ActorIdentity: actorIdentity}
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("Should be able to read an inbox user if the calling user is member of the inbox", func(t *testing.T) {
			err := sec.ReadInboxUser(models.InboxUser{InboxId: inboxId1, OrganizationId: orgId}, []models.InboxUser{
				{InboxId: inboxId1},
			})
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})
		t.Run("Should not be able to read an inbox user if the calling user is not a member of the inbox", func(t *testing.T) {
			err := sec.ReadInboxUser(models.InboxUser{InboxId: inboxId1, OrganizationId: orgId}, []models.InboxUser{
				{InboxId: inboxId2},
			})
			if err == nil {
				t.Errorf("Expected error, got nil")
			}
		})
	})
}

func Test_CreateInboxUser(t *testing.T) {
	t.Run("admin", func(t *testing.T) {
		orgId := utils.TextToUUID("orgId")
		anotherOrgId := utils.TextToUUID("anotherOrgId")
		adminTestInboxId := uuid.MustParse("00000000-0000-0000-0000-000000000000")

		creds := models.Credentials{
			RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
			OrganizationId: orgId,
		}

		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("Should be able to create an inbox user in any inbox", func(t *testing.T) {
			userIdString := "11111111-1111-1111-1111-111111111111"
			createInputTargetUserId := uuid.MustParse(userIdString)
			err := sec.CreateInboxUser(
				models.CreateInboxUserInput{
					InboxId: adminTestInboxId,
					UserId:  createInputTargetUserId,
				}, nil, models.Inbox{
					Id: adminTestInboxId, OrganizationId: orgId,
				}, []models.Grant{{OrganizationId: orgId}},
			)
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})

		t.Run("Should not be able to create an inbox user in another org", func(t *testing.T) {
			userIdString := "11111111-1111-1111-1111-111111111111"
			userIdParsed := uuid.MustParse(userIdString)
			err := sec.CreateInboxUser(
				models.CreateInboxUserInput{
					InboxId: adminTestInboxId,
					UserId:  userIdParsed,
				}, nil, models.Inbox{
					Id: adminTestInboxId, OrganizationId: anotherOrgId,
				}, []models.Grant{{OrganizationId: anotherOrgId}},
			)
			if err == nil {
				t.Errorf("Expected an error, got %v", err)
			}
		})
	})

	t.Run("non admin", func(t *testing.T) {
		organizationId_nonadmin := "orgId"
		actorIdentity_nonadmin := models.Identity{
			UserId: models.UserId("00000000-0000-0000-0000-000000000000"),
		}

		// Use distinct UUIDs for target inbox vs actor's own inboxes for negative tests
		targetInboxId := uuid.MustParse("11111111-1111-1111-1111-111111111111")
		actorsOwnInboxId := uuid.MustParse("22222222-2222-2222-2222-222222222222")

		creds := models.Credentials{
			RoleBindings:   models.NativeRoleBindings([]models.Role{models.BUILDER}),
			OrganizationId: utils.TextToUUID(organizationId_nonadmin), ActorIdentity: actorIdentity_nonadmin,
		}
		orgIdNonAdmin := creds.OrganizationId
		sec := security.EnforceSecurityInboxes{
			EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
			Credentials:     creds,
		}

		t.Run("Should be able to create an inbox user in an inbox if the calling user is admin of the inbox", func(t *testing.T) {
			actorMemberUserId := uuid.MustParse("00000000-0000-0000-0000-000000000000")
			createInputTargetUserId := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")

			err := sec.CreateInboxUser(
				models.CreateInboxUserInput{
					InboxId: targetInboxId,
					UserId:  createInputTargetUserId,
				}, // Attempting to create in targetInboxId
				[]models.InboxUser{{
					InboxId: targetInboxId,
					Role:    models.InboxUserRoleAdmin, UserId: actorMemberUserId,
				}}, // Actor is admin of targetInboxId
				models.Inbox{Id: targetInboxId, OrganizationId: orgIdNonAdmin},
				[]models.Grant{{OrganizationId: orgIdNonAdmin}},
			)
			if err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
		})

		t.Run("Should not be able to create an inbox user in an inbox if the calling user is not member of the inbox", func(t *testing.T) {
			actorMemberUserId := uuid.MustParse("00000000-0000-0000-0000-000000000000")
			createInputTargetUserId := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
			err := sec.CreateInboxUser(
				models.CreateInboxUserInput{
					InboxId: targetInboxId,
					UserId:  createInputTargetUserId,
				}, // Attempting to create in targetInboxId
				[]models.InboxUser{{
					InboxId: actorsOwnInboxId,
					Role:    models.InboxUserRoleAdmin, UserId: actorMemberUserId,
				}}, // Actor is admin of a *different* inbox
				models.Inbox{Id: targetInboxId, OrganizationId: orgIdNonAdmin},
				[]models.Grant{{OrganizationId: orgIdNonAdmin}},
			)
			if err == nil {
				t.Errorf("Expected an error, got %v", err)
			}
		})

		t.Run("Should not be able to create an inbox user in an inbox if the calling user is not admin of the inbox", func(t *testing.T) {
			actorMemberUserId := uuid.MustParse("00000000-0000-0000-0000-000000000000")
			createInputTargetUserId := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
			err := sec.CreateInboxUser(
				models.CreateInboxUserInput{
					InboxId: targetInboxId,
					UserId:  createInputTargetUserId,
				}, // Attempting to create in targetInboxId
				[]models.InboxUser{{
					InboxId: targetInboxId,
					Role:    models.InboxUserRoleMember, UserId: actorMemberUserId,
				}}, // Actor is only a member, not admin
				models.Inbox{Id: targetInboxId, OrganizationId: orgIdNonAdmin},
				[]models.Grant{{OrganizationId: orgIdNonAdmin}},
			)
			if err == nil {
				t.Errorf("Expected an error, got %v", err)
			}
		})

		t.Run("Target user without a grant on the inbox organization is rejected", func(t *testing.T) {
			actorMemberUserId := uuid.MustParse("00000000-0000-0000-0000-000000000000")
			createInputTargetUserId := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
			err := sec.CreateInboxUser(
				models.CreateInboxUserInput{InboxId: targetInboxId, UserId: createInputTargetUserId},
				[]models.InboxUser{{
					InboxId: targetInboxId,
					Role:    models.InboxUserRoleAdmin, UserId: actorMemberUserId,
				}}, // Actor is admin of the target inbox
				models.Inbox{Id: targetInboxId, OrganizationId: orgIdNonAdmin},
				[]models.Grant{{OrganizationId: utils.TextToUUID("anotherOrgId")}},
			)
			if err == nil {
				t.Errorf("Expected an error, got nil")
			}
		})

		t.Run("Target user without any grant is rejected", func(t *testing.T) {
			err := sec.CreateInboxUser(
				models.CreateInboxUserInput{InboxId: targetInboxId},
				[]models.InboxUser{{InboxId: targetInboxId, Role: models.InboxUserRoleAdmin}},
				models.Inbox{Id: targetInboxId, OrganizationId: orgIdNonAdmin},
				nil,
			)
			if err == nil {
				t.Error("Expected an error, got nil")
			}
		})
	})
}

// A user can be a member of inboxes in several organizations, but only has
// access to those of the organization they are currently logged in to.
func Test_InboxUser_member_of_inbox_in_another_org(t *testing.T) {
	creds := models.Credentials{
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.BUILDER}),
		OrganizationId: utils.TextToUUID("orgId"),
	}
	sec := security.EnforceSecurityInboxes{
		EnforceSecurity: &security.EnforceSecurityImpl{Credentials: creds},
		Credentials:     creds,
	}
	inboxUser := models.InboxUser{
		InboxId:        uuid.New(),
		OrganizationId: utils.TextToUUID("anotherOrgId"),
		Role:           models.InboxUserRoleAdmin,
	}

	assert.ErrorIs(t, sec.ReadInboxUser(inboxUser, []models.InboxUser{inboxUser}), models.ForbiddenError)
	assert.ErrorIs(t, sec.UpdateInboxUser(inboxUser, []models.InboxUser{inboxUser}), models.ForbiddenError)
}
