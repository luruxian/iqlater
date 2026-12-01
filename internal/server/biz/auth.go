package biz

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/fx"
	"golang.org/x/crypto/bcrypt"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/log"
)

const OIDC_ONLY_PLACEHOLDER = "!OIDC_SSO_ONLY!"

const (
	AdminSessionIdle    = 30 * 24 * time.Hour
	AdminSessionMaximum = 90 * 24 * time.Hour
	AdminSessionRenewal = 7 * 24 * time.Hour
)

// HashPassword hashes a password using bcrypt.
func HashPassword(password string) (string, error) {
	if password == OIDC_ONLY_PLACEHOLDER {
		return OIDC_ONLY_PLACEHOLDER, nil
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("failed to hash password: %w", err)
	}

	return hex.EncodeToString(hashedPassword), nil
}

// VerifyPassword verifies a password against a hash.
func VerifyPassword(hashedPassword, password string) error {
	if hashedPassword == OIDC_ONLY_PLACEHOLDER {
		return ErrOIDCLoginRequired
	}

	decodedHashedPassword, err := hex.DecodeString(hashedPassword)
	if err != nil {
		return fmt.Errorf("failed to decode hashed password: %w", err)
	}

	return bcrypt.CompareHashAndPassword(decodedHashedPassword, []byte(password))
}

type AuthServiceParams struct {
	fx.In

	SystemService *SystemService
	APIKeyService *APIKeyService
	UserService   *UserService
	OIDCService   *OIDCService
	Ent           *ent.Client
	AllowNoAuth   bool `name:"allow_no_auth"`

	// CompanyService is optional; without it companies are read from the Ent client.
	CompanyService *CompanyService `optional:"true"`
}

func NewAuthService(params AuthServiceParams) *AuthService {
	return &AuthService{
		AbstractService: &AbstractService{
			db: params.Ent,
		},
		SystemService: params.SystemService,
		APIKeyService: params.APIKeyService,
		UserService:   params.UserService,
		OIDCService:   params.OIDCService,
		AllowNoAuth:   params.AllowNoAuth,

		CompanyService: params.CompanyService,
	}
}

type AuthService struct {
	*AbstractService

	SystemService *SystemService
	APIKeyService *APIKeyService
	UserService   *UserService
	OIDCService   *OIDCService
	AllowNoAuth   bool

	CompanyService *CompanyService
}

// GenerateSecretKey generates a random secret key for JWT.
func GenerateSecretKey() (string, error) {
	bytes := make([]byte, 32) // 256 bits

	_, err := rand.Read(bytes)
	if err != nil {
		return "", fmt.Errorf("failed to generate random bytes: %w", err)
	}

	return hex.EncodeToString(bytes), nil
}

// GenerateJWTToken generates a JWT token for a user.
func (s *AuthService) GenerateJWTToken(ctx context.Context, user *ent.User) (string, error) {
	now := time.Now()
	return s.GenerateJWTTokenAt(ctx, user, now, now)
}

func (s *AuthService) GenerateJWTTokenAt(ctx context.Context, user *ent.User, now, authTime time.Time) (string, error) {
	secretKey, err := authz.RunWithSystemBypass(ctx, "auth-get-secret-key", func(bypassCtx context.Context) (string, error) {
		return s.SystemService.SecretKey(bypassCtx)
	})
	if err != nil {
		return "", fmt.Errorf("failed to get secret key: %w", err)
	}
	expiresAt := now.Add(AdminSessionIdle)
	maximumExpiresAt := authTime.Add(AdminSessionMaximum)
	if expiresAt.After(maximumExpiresAt) {
		expiresAt = maximumExpiresAt
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"user_id":   user.ID,
		"iat":       now.Unix(),
		"auth_time": authTime.Unix(),
		"exp":       expiresAt.Unix(),
	})

	tokenString, err := token.SignedString([]byte(secretKey))
	if err != nil {
		return "", fmt.Errorf("failed to generate token: %w", err)
	}

	return tokenString, nil
}

// AuthenticateUser authenticates a user with email and password.
func (s *AuthService) AuthenticateUser(
	ctx context.Context,
	email, password string,
) (*ent.User, error) {
	u, err := authz.RunWithSystemBypass(ctx, "auth-lookup", func(bypassCtx context.Context) (*ent.User, error) {
		client := s.entFromContext(bypassCtx)

		return client.User.Query().
			Where(user.EmailEQ(email)).
			Where(user.StatusEQ(user.StatusActivated)).
			WithRoles().
			Only(bypassCtx)
	})
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("invalid email or password: %w", ErrInvalidPassword)
		}

		log.Error(ctx, "failed to get user", log.Cause(err))

		return nil, ErrInternal
	}

	if s.OIDCService != nil && s.OIDCService.IsUserRestrictedToOIDC(ctx, u) {
		return nil, ErrOIDCLoginRequired
	}

	err = VerifyPassword(u.Password, password)
	if err != nil {
		return nil, fmt.Errorf("invalid email or password %w", ErrInvalidPassword)
	}

	if err := s.CheckUserCompanyActive(ctx, u); err != nil {
		return nil, err
	}

	log.Debug(ctx, "user authenticated", log.Int("user_id", u.ID))

	return u, nil
}

// AuthenticateJWTToken validates a JWT token and returns the user.
func (s *AuthService) AuthenticateJWTToken(ctx context.Context, tokenString string) (*ent.User, error) {
	claims, err := s.parseJWTClaims(ctx, tokenString)
	if err != nil {
		return nil, err
	}
	if authTime, ok := jwtTimeClaim(claims, "auth_time"); ok && !time.Now().Before(authTime.Add(AdminSessionMaximum)) {
		return nil, fmt.Errorf("%w: maximum session age exceeded", ErrInvalidJWT)
	}

	userID, ok := claims["user_id"].(float64)
	if !ok {
		return nil, fmt.Errorf("%w: invalid token claims", ErrInvalidJWT)
	}

	u, err := authz.RunWithSystemBypass(ctx, "auth-lookup", func(bypassCtx context.Context) (*ent.User, error) {
		return s.UserService.GetUserByID(bypassCtx, int(userID))
	})
	if err != nil {
		return nil, fmt.Errorf("%w: failed to get user: %w", ErrInvalidJWT, err)
	}
	if u.Status != user.StatusActivated {
		return nil, fmt.Errorf("%w: user not activated", ErrInvalidJWT)
	}
	if err := s.CheckUserCompanyActive(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *AuthService) parseJWTClaims(ctx context.Context, tokenString string) (jwt.MapClaims, error) {
	secretKey, err := authz.RunWithSystemBypass(ctx, "auth-get-secret-key", func(bypassCtx context.Context) (string, error) {
		return s.SystemService.SecretKey(bypassCtx)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get secret key: %w", err)
	}

	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (any, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("%w: unexpected signing method: %v", ErrInvalidJWT, token.Header["alg"])
		}

		return []byte(secretKey), nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: failed to parse jwt token: %w", ErrInvalidJWT, err)
	}

	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return nil, fmt.Errorf("%w: invalid token", ErrInvalidJWT)
	}
	return claims, nil
}

func (s *AuthService) RefreshJWTToken(ctx context.Context, tokenString string, now time.Time) (string, bool, error) {
	claims, err := s.parseJWTClaims(ctx, tokenString)
	if err != nil {
		return "", false, err
	}
	expiresAt, ok := jwtTimeClaim(claims, "exp")
	if !ok || expiresAt.Sub(now) >= AdminSessionRenewal {
		return "", false, nil
	}
	authTime, ok := jwtTimeClaim(claims, "auth_time")
	if !ok {
		return "", false, nil
	}
	if !now.Before(authTime.Add(AdminSessionMaximum)) {
		return "", false, fmt.Errorf("%w: maximum session age exceeded", ErrInvalidJWT)
	}
	if !now.Add(AdminSessionIdle).Before(authTime.Add(AdminSessionMaximum)) && !expiresAt.Before(authTime.Add(AdminSessionMaximum)) {
		return "", false, nil
	}
	userID, ok := claims["user_id"].(float64)
	if !ok {
		return "", false, fmt.Errorf("%w: invalid token claims", ErrInvalidJWT)
	}
	authenticatedUser, err := authz.RunWithSystemBypass(ctx, "auth-lookup", func(bypassCtx context.Context) (*ent.User, error) {
		return s.UserService.GetUserByID(bypassCtx, int(userID))
	})
	if err != nil {
		if ent.IsNotFound(err) {
			return "", false, fmt.Errorf("%w: failed to get user: %w", ErrInvalidJWT, err)
		}
		return "", false, fmt.Errorf("failed to get user: %w", err)
	}
	if authenticatedUser.Status != user.StatusActivated {
		return "", false, fmt.Errorf("%w: user not activated", ErrInvalidJWT)
	}
	if err := s.CheckUserCompanyActive(ctx, authenticatedUser); err != nil {
		return "", false, err
	}
	refreshed, err := s.GenerateJWTTokenAt(ctx, authenticatedUser, now, authTime)
	if err != nil {
		return "", false, err
	}
	return refreshed, true, nil
}

func jwtTimeClaim(claims jwt.MapClaims, name string) (time.Time, bool) {
	value, ok := claims[name].(float64)
	if !ok || value <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(value), 0), true
}

func (s *AuthService) AuthenticateAPIKey(ctx context.Context, key string) (*ent.APIKey, error) {
	apiKey, err := authz.RunWithSystemBypass(ctx, "auth-lookup", func(bypassCtx context.Context) (*ent.APIKey, error) {
		return s.APIKeyService.GetAPIKey(bypassCtx, key)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get api key: %w", err)
	}

	if apiKey.Status != apikey.StatusEnabled {
		return nil, fmt.Errorf("api key not enabled: %w", ErrInvalidAPIKey)
	}

	proj, err := apiKey.Project(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get api key project: %w", err)
	}

	if proj == nil || proj.Status != project.StatusActive {
		return nil, fmt.Errorf("api key project not valid: %w", ErrInvalidAPIKey)
	}

	if apiKey.Type == apikey.TypeNoauth {
		return nil, fmt.Errorf("noauth api key is only available when api auth is disabled: %w", ErrInvalidAPIKey)
	}

	if err := s.checkAPIKeyCreator(ctx, apiKey); err != nil {
		return nil, err
	}

	// The creator (loaded above) belongs to the project's company, so its cached company is reused.
	var creatorCompany *ent.Company
	if apiKey.Edges.User != nil {
		creatorCompany = apiKey.Edges.User.Edges.Company
	}

	if err := s.ensureCompanyActive(ctx, proj.CompanyID, creatorCompany); err != nil {
		return nil, err
	}

	return apiKey, nil
}

// checkAPIKeyCreator rejects a key whose creator is no longer an active member of
// the key's project, so deactivating or removing an employee revokes every key they made.
func (s *AuthService) checkAPIKeyCreator(ctx context.Context, apiKey *ent.APIKey) error {
	if apiKey.UserID == 0 || s.UserService == nil {
		return nil
	}

	creator, err := authz.RunWithSystemBypass(ctx, "auth-lookup", func(bypassCtx context.Context) (*ent.User, error) {
		return s.UserService.GetUserByID(bypassCtx, apiKey.UserID)
	})
	if err != nil {
		return fmt.Errorf("api key creator not found: %w", ErrInvalidAPIKey)
	}

	if creator.Status != user.StatusActivated {
		return fmt.Errorf("api key creator not activated: %w", ErrInvalidAPIKey)
	}

	if creator.IsOwner {
		apiKey.Edges.User = creator
		return nil
	}

	for _, membership := range creator.Edges.ProjectUsers {
		if membership.ProjectID == apiKey.ProjectID {
			if memberSuspendedInProject(creator, apiKey.ProjectID) {
				return fmt.Errorf("api key creator: %w", ErrMemberSuspended)
			}

			// The APIKey read rule uses the creator to scope what this key can see.
			apiKey.Edges.User = creator
			return nil
		}
	}

	return fmt.Errorf("api key creator is not a member of the key's project: %w", ErrInvalidAPIKey)
}

// AuthenticateNoAuth always rejects: iqlater disables the upstream no-auth API key regardless
// of allow_no_auth, so every model call needs a real API key. The config and enum stay for upstream merges.
func (s *AuthService) AuthenticateNoAuth(_ context.Context) (*ent.APIKey, error) {
	return nil, fmt.Errorf("%w: API key required", ErrInvalidAPIKey)
}
