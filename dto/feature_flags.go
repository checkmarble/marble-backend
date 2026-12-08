package dto

type FeatureFlagsDto struct {
	Flags map[string]string `json:"flags" binding:"required"`
}

type OrganizationFeatureFlagsDto struct {
	Flags map[string]bool `json:"flags"`
}
