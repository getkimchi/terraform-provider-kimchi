package provider

import (
	"encoding/json"
	"net/http"
	"strings"
)

const (
	fakeImageImporting = "STATUS_IMPORTING"
	fakeImageReady     = "STATUS_READY"
	fakeImageFailed    = "STATUS_FAILED"
)

type fakeTemplateImageRefusal struct {
	message      string
	registryFail bool
}

type fakeTemplateImageOptions struct {
	firstStatus         string
	statuses            []string
	errorMessage        string
	alwaysReady         bool
	concurrentReference string
	refusals            map[string]fakeTemplateImageRefusal
}

type fakeTemplateWriteError struct {
	status          int
	message         string
	fieldViolations []map[string]string
}

func (f *fakeAPI) prepareCreatedTemplateImage(w http.ResponseWriter, template *fakeTemplate, request *fakeTemplateRequest) bool {
	reference := fakeRequestedImage(request)
	requestedReference := ""
	if reference != nil {
		requestedReference = *reference
	}
	if !f.checkTemplateImageUserRequest(w, requestedReference, fakeRequestedImageUser(request)) {
		return false
	}
	if reference == nil || *reference == "" {
		return true
	}
	if !f.checkTemplateImageRequest(w, *reference) {
		return false
	}
	f.startTemplateImage(template, *reference)
	fakeApplyCreatedTemplateImageUser(template)
	return f.checkTemplateImageDependencies(w, template)
}

func (f *fakeAPI) prepareUpdatedTemplateImage(w http.ResponseWriter, stored, updated *fakeTemplate, request *fakeTemplateRequest) bool {
	updated.LastReadyImageReference = stored.LastReadyImageReference
	updated.ImageUsersByReference = fakeCopyImageUsers(stored.ImageUsersByReference)
	reference := fakeRequestedImage(request)
	requestedReference := stored.ImageReference
	if reference != nil {
		requestedReference = *reference
	}
	if !f.checkTemplateImageUserRequest(w, requestedReference, fakeRequestedImageUser(request)) {
		return false
	}
	switch {
	case reference == nil:
		updated.ImageReference = stored.ImageReference
		updated.ImageStatus = stored.ImageStatus
		updated.ImageErrorMessage = stored.ImageErrorMessage
		updated.ImageStatusScript = append([]string(nil), stored.ImageStatusScript...)
	case *reference == "":
	case *reference == stored.LastReadyImageReference:
		updated.ImageReference = *reference
		updated.ImageStatus = fakeImageReady
		updated.ImageErrorMessage = ""
		updated.ImageStatusScript = nil
	case *reference == stored.ImageReference && stored.ImageStatus != fakeImageFailed:
		updated.ImageReference = stored.ImageReference
		updated.ImageStatus = stored.ImageStatus
		updated.ImageErrorMessage = stored.ImageErrorMessage
		updated.ImageStatusScript = append([]string(nil), stored.ImageStatusScript...)
	default:
		if !f.checkTemplateImageRequest(w, *reference) {
			return false
		}
		f.startTemplateImage(updated, *reference)
	}
	fakeApplyUpdatedTemplateImageUser(stored, updated, reference)
	return f.checkTemplateImageDependencies(w, updated)
}

func fakeRequestedImage(request *fakeTemplateRequest) *string {
	if request.Spec == nil {
		return nil
	}
	return request.Spec.ImageReference
}

func (f *fakeAPI) checkTemplateImageRequest(w http.ResponseWriter, reference string) bool {
	slash := strings.LastIndex(reference, "/")
	colon := strings.LastIndex(reference, ":")
	if colon <= slash || colon == len(reference)-1 {
		fakeWorkspaceError(w, http.StatusBadRequest, "the image address must include a tag")
		return false
	}
	if reference[colon+1:] == "latest" {
		fakeWorkspaceError(w, http.StatusBadRequest, "the image tag must not be latest")
		return false
	}
	if refusal, ok := f.templateImageOptions.refusals[reference]; ok {
		violations := []map[string]string(nil)
		if refusal.registryFail {
			violations = append(violations, map[string]string{"field": "error_code", "description": "IMAGE_ERROR_CODE_IMAGE_NOT_FOUND"})
		}
		f.writeFakeTemplateError(w, http.StatusBadRequest, refusal.message, violations)
		return false
	}
	return true
}

func (f *fakeAPI) startTemplateImage(template *fakeTemplate, reference string) {
	status := f.templateImageOptions.firstStatus
	if status == "" {
		status = fakeImageImporting
	}
	if f.templateImageOptions.alwaysReady {
		status = fakeImageReady
	}
	template.ImageReference = reference
	template.ImageStatus = status
	template.ImageErrorMessage = f.templateImageOptions.errorMessage
	template.ImageStatusScript = append([]string(nil), f.templateImageOptions.statuses...)
	if status == fakeImageReady {
		template.LastReadyImageReference = reference
	}
	f.templateImageOptions.firstStatus = ""
	f.templateImageOptions.statuses = nil
	f.templateImageOptions.errorMessage = ""
}

func (f *fakeAPI) checkTemplateImageDependencies(w http.ResponseWriter, template *fakeTemplate) bool {
	if template.ImageReference != "" && len(template.Packages) > 0 {
		fakeWorkspaceError(w, http.StatusBadRequest, "imageReference and dependencies cannot be combined")
		return false
	}
	return true
}

func (f *fakeAPI) applyTemplateImageRead(template *fakeTemplate) {
	if template.ImageReference == "" {
		return
	}
	if len(template.ImageStatusScript) > 0 {
		template.ImageStatus = template.ImageStatusScript[0]
		template.ImageStatusScript = template.ImageStatusScript[1:]
		if template.ImageStatus == fakeImageReady {
			template.LastReadyImageReference = template.ImageReference
		}
	}
	if f.templateImageOptions.concurrentReference != "" {
		template.ImageReference = f.templateImageOptions.concurrentReference
		template.ImageStatus = fakeImageReady
		f.templateImageOptions.concurrentReference = ""
	}
}

func (f *fakeAPI) addTemplateImageJSON(spec map[string]any, template *fakeTemplate) {
	f.addTemplateImageUserJSON(spec, template)
	if template.ImageReference == "" {
		f.putEmpty(spec, "imageReference", "")
		f.putEmpty(spec, "image", map[string]any{})
		return
	}
	spec["imageReference"] = template.ImageReference
	image := map[string]any{"status": template.ImageStatus}
	if template.ImageErrorMessage != "" {
		image["errorMessage"] = template.ImageErrorMessage
	}
	spec["image"] = image
}

func fakeTemplateWorkspaceImage(template *fakeTemplate) (string, bool) {
	if template.ImageReference == "" {
		return "", true
	}
	if template.ImageStatus == fakeImageReady {
		return template.ImageReference, true
	}
	if template.LastReadyImageReference != "" {
		return template.LastReadyImageReference, true
	}
	return "", false
}

func (f *fakeAPI) writeTemplateError(w http.ResponseWriter) {
	failure := f.templateWriteErrors[0]
	f.templateWriteErrors = f.templateWriteErrors[1:]
	f.writeFakeTemplateError(w, failure.status, failure.message, failure.fieldViolations)
}

func (f *fakeAPI) writeFakeTemplateError(w http.ResponseWriter, status int, message string, violations []map[string]string) {
	w.WriteHeader(status)
	response := map[string]any{"message": message}
	if len(violations) > 0 {
		response["fieldViolations"] = violations
	}
	_ = json.NewEncoder(w).Encode(response)
}

func (f *fakeAPI) setTemplateImageStatuses(first string, following []string, errorMessage string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.templateImageOptions.firstStatus = first
	f.templateImageOptions.statuses = append([]string(nil), following...)
	f.templateImageOptions.errorMessage = errorMessage
}

func (f *fakeAPI) setTemplateImagesAlwaysReady(ready bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.templateImageOptions.alwaysReady = ready
}

func (f *fakeAPI) setTemplateImageConcurrentReference(reference string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.templateImageOptions.concurrentReference = reference
}

func (f *fakeAPI) setTemplateImageRefusal(reference, message string, registryFail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.templateImageOptions.refusals == nil {
		f.templateImageOptions.refusals = map[string]fakeTemplateImageRefusal{}
	}
	f.templateImageOptions.refusals[reference] = fakeTemplateImageRefusal{message: message, registryFail: registryFail}
}

func (f *fakeAPI) setTemplateWriteError(status int, message string, violations ...map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.templateWriteErrors = append(f.templateWriteErrors, fakeTemplateWriteError{status: status, message: message, fieldViolations: violations})
}
