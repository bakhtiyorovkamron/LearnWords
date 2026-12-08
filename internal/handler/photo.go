package handler

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"learnwords/internal/domain"
	"learnwords/internal/service"
)

type PhotoHandler struct{ svc *service.PhotoImportService }

func NewPhotoHandler(svc *service.PhotoImportService) *PhotoHandler { return &PhotoHandler{svc: svc} }

// multipart framing on top of the image itself
const photoFormOverhead = 1 << 20

// Import handles POST /api/photo-import (multipart, field "image": JPEG/PNG/WebP/GIF, ≤ 5 MB)
// → {words: [{word, article, word_type, translation, full_word, already_added}], remaining, credits,
// partial, tiles} (a big photo is read in tiles; partial: some of them failed)
// (remaining: today's free photos left, null = unlimited; credits: purchased photos left).
// The words are NOT saved: the client shows them, and the chosen ones are saved with
// POST /api/search-word/add. Costs one unit of photo_import: a free daily one, or a purchased
// credit once those are used up (403 feature_disabled, 429 daily_limit when neither is left); the
// unit is given back to its source if the AI could read nothing. Of the free photos, at most
// domain.FreeVisionPhotos a day may be read by the AI's vision (what OCR cannot read); past them a
// credit pays instead, and without one it is 422 photo_needs_ai (nothing is charged). The AI out
// of credit or overloaded is 503 ai_unavailable (nothing is charged either).
func (h *PhotoHandler) Import(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxPhotoBytes+photoFormOverhead)
	fh, err := c.FormFile("image")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, errorResponse{Error: "image is too large"})
			return
		}
		badRequest(c, `multipart field "image" is required`)
		return
	}
	if fh.Size > service.MaxPhotoBytes {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, errorResponse{Error: "image is too large"})
		return
	}
	f, err := fh.Open()
	if err != nil {
		badRequest(c, "cannot read the image")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, service.MaxPhotoBytes+1))
	if err != nil {
		badRequest(c, "cannot read the image")
		return
	}
	res, err := h.svc.Import(c.Request.Context(), userID(c), data)
	if err != nil {
		writeError(c, err)
		return
	}
	if res.Words == nil {
		res.Words = []domain.PhotoWord{}
	}
	c.JSON(http.StatusOK, res)
}
