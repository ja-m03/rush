package httpapi_test

import (
	"testing"

	"rush/internal/contracttest"
	"rush/internal/httpapi"
)

// The published contract lists exactly the routes the service serves.
func TestContractMatchesRoutes(t *testing.T) {
	contracttest.Matches(t, "../../contracts/openapi.yaml", httpapi.New(httpapi.Options{}).Routes())
}
