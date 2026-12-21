package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"dumpstore/internal/auth"
)

// reUsername allows letters, digits, underscores, hyphens, and dots — no
// shell-special characters.
var reUsername = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9._-]{0,62}$`)

// verifyCurrentPassword fails with 401 unless pw is the admin password.
// Both credential changes require it: a stolen or forgotten-open session
// alone must not be able to lock the admin out (#271).
func (h *Handler) verifyCurrentPassword(pw string) error {
	var hash string
	h.authCfg.View(func(c *auth.Config) { hash = c.PasswordHash })
	if hash == "" || auth.VerifyPassword(hash, []byte(pw)) != nil {
		return errStatus(http.StatusUnauthorized, errors.New("current password is incorrect"))
	}
	return nil
}

func (h *Handler) changePassword(ctx context.Context, in struct {
	Body ChangePasswordRequest `body:""`
}) (TaskResult, error) {
	req := in.Body
	if err := h.verifyCurrentPassword(req.CurrentPassword); err != nil {
		return TaskResult{}, err
	}
	if len(req.NewPassword) == 0 {
		return TaskResult{}, errStatus(http.StatusBadRequest, errors.New("new password must not be empty"))
	}
	hash, err := auth.HashPassword([]byte(req.NewPassword))
	if err != nil {
		return TaskResult{}, errors.New("failed to hash password")
	}
	out, err := h.runOp(ctx, "auth_set_password.yml", map[string]string{
		"config_path":   h.configPath,
		"password_hash": hash,
	})
	if err != nil {
		return TaskResult{}, playbookError(err, out)
	}
	// Update in-memory config so subsequent logins use the new hash immediately.
	var username string
	h.authCfg.Update(func(c *auth.Config) {
		c.PasswordHash = hash
		username = c.Username
	})
	// Rotating the password is what an admin does after a suspected
	// compromise: sessions issued under the old password, a stolen cookie
	// included, must not outlive it (#271). The caller signs in again too.
	h.authStore.DeleteAll()

	auditLog(ctx, "auth.change_password", username, nil)
	return TaskResult{Tasks: out.Steps()}, nil
}

// ChangePasswordRequest is the PUT /api/v1/auth/password body.
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *Handler) changeUsername(ctx context.Context, in struct {
	Body ChangeUsernameRequest `body:""`
}) (TaskResult, error) {
	req := in.Body
	if err := h.verifyCurrentPassword(req.CurrentPassword); err != nil {
		return TaskResult{}, err
	}
	if !reUsername.MatchString(req.Username) {
		return TaskResult{}, errStatus(http.StatusBadRequest, errors.New("invalid username: use letters, digits, underscores, hyphens, dots; must start with a letter"))
	}
	out, err := h.runOp(ctx, "auth_set_username.yml", map[string]string{
		"config_path": h.configPath,
		"username":    req.Username,
	})
	if err != nil {
		return TaskResult{}, playbookError(err, out)
	}
	auditLog(ctx, "auth.change_username", req.Username, nil)

	h.authCfg.Update(func(c *auth.Config) { c.Username = req.Username })

	// Invalidate all sessions — the username changed so everyone must re-login.
	h.authStore.DeleteAll()
	return TaskResult{Tasks: out.Steps()}, nil
}

// ChangeUsernameRequest is the PUT /api/v1/auth/username body.
type ChangeUsernameRequest struct {
	Username        string `json:"username"`
	CurrentPassword string `json:"current_password" doc:"The admin's current password (#271)"`
}
