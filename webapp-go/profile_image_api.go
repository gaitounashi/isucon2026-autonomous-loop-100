package isureal

import (
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
)

type profileImageResult struct {
	Status       string     `db:"status"`
	OldImageID   *string    `db:"old_image_id"`
	OldCreatedAt *time.Time `db:"old_created_at"`
}

func putProfileImageHandler(h *HandlerContext) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if c.Request().Header.Get("Content-Type") != "image/jpeg" {
			return NewAPIError(http.StatusUnsupportedMediaType, "unsupported_media_type")
		}
		data, valid, dimTooLarge, payloadTooBig, err := ReadBoundedProfileJPEG(
			c.Request().Body,
			c.Request().ContentLength,
			MaxUploadBodyBytes,
			512,
		)
		if err != nil {
			return err
		}
		if payloadTooBig {
			c.Request().Close = true
			return NewAPIError(http.StatusRequestEntityTooLarge, "request_entity_too_large")
		}
		if !valid {
			c.Set("abuse", "invalid_image")
			c.Request().Close = true
			return NewAPIError(http.StatusBadRequest, "invalid_profile_image")
		}
		if dimTooLarge {
			c.Request().Close = true
			return NewAPIError(http.StatusBadRequest, "invalid_profile_image")
		}

		ctx := c.Request().Context()
		userID := GetSession(c).UserID
		imageID := newUUID()
		now := time.Now().UTC()
		h.Images.Put(imageID, now, data)
		h.Prefetch.MarkLocal(imageID)
		defer h.Prefetch.UnmarkLocal(imageID)

		dbImagePayload := data
		if h.PeerImages != nil && h.PeerImages.SkipDBWrite() {
			dbImagePayload = []byte{}
		}

		var res profileImageResult
		if err := h.DB.GetContext(ctx, &res, `
			SELECT status, old_image_id, old_created_at
			FROM isureal_put_profile_image($1, $2, $3, $4, $5)
		`, userID, imageID, dbImagePayload, now, imageInitBoundary); err != nil {
			h.Images.Delete(imageID, now)
			return err
		}

		switch res.Status {
		case "ok":
			// proceed
		case "account_not_found":
			h.Images.Delete(imageID, now)
			return NewAPIError(http.StatusNotFound, "account_not_found")
		default:
			h.Images.Delete(imageID, now)
			return fmt.Errorf("unexpected profile image status: %s", res.Status)
		}

		InvalidateSessionsForUser(userID) // also drops this user's image meta (old profile image)
		if key := GetSession(c).User.ImageKey; len(key) > 0 {
			setCachedImageMeta(imageID, cachedImageMeta{OwnerUserID: userID, SigningKey: key, MediaType: "image/jpeg", CreatedAt: now}, imageMetaCacheGeneration())
		}
		if res.OldImageID != nil && res.OldCreatedAt != nil && !res.OldCreatedAt.Before(imageInitBoundary) {
			h.Images.Delete(*res.OldImageID, *res.OldCreatedAt)
		}
		return c.NoContent(http.StatusNoContent)
	}
}

func deleteProfileImageHandler(h *HandlerContext) echo.HandlerFunc {
	return func(c *echo.Context) error {
		ctx := c.Request().Context()
		userID := GetSession(c).UserID

		var res profileImageResult
		if err := h.DB.GetContext(ctx, &res, `
			SELECT status, old_image_id, old_created_at
			FROM isureal_delete_profile_image($1, $2)
		`, userID, imageInitBoundary); err != nil {
			return err
		}

		switch res.Status {
		case "ok":
			// proceed
		case "account_not_found":
			return NewAPIError(http.StatusNotFound, "account_not_found")
		default:
			return fmt.Errorf("unexpected delete profile image status: %s", res.Status)
		}

		InvalidateSessionsForUser(userID)
		if res.OldImageID != nil && res.OldCreatedAt != nil && !res.OldCreatedAt.Before(imageInitBoundary) {
			h.Images.Delete(*res.OldImageID, *res.OldCreatedAt)
		}
		return c.NoContent(http.StatusNoContent)
	}
}
