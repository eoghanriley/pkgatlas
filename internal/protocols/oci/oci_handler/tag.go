package oci_handler

import "github.com/gin-gonic/gin"

// listTags returns all tags
func (h *Handler) listTags(c *gin.Context) {
	name := c.Param("name")
	ctx := c.Request.Context()

	pkg, err := h.metadata.GetPackage(ctx, "oci", name)
	if err != nil {
		h.sendError(c, 404, "NAME_UNKNOWN", "image not found")
		return
	}

	tags, err := h.ociStore.ListTags(ctx, pkg.ID)
	if err != nil {
		h.sendError(c, 500, "INTERNAL_ERROR", err.Error())
		return
	}

	tagNames := make([]string, len(tags))
	for i, tag := range tags {
		tagNames[i] = tag.Tag
	}

	c.JSON(200, gin.H{
		"name": name,
		"tags": tagNames,
	})
}
