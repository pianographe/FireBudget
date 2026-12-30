package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
)

func internalFailure(w http.ResponseWriter, r *http.Request, err error) {
	apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
}

func validationError(w http.ResponseWriter, r *http.Request, msg string) {
	apperror.Write(w, apperror.New(apperror.KindBadRequest, "VALIDATION_ERROR", msg, nil), middleware.RequestIDFrom(r.Context()))
}

// Refuser les clés répétées, les valeurs nulles et les documents concaténés.
func readObject(reader io.Reader) map[string]json.RawMessage {
	d := json.NewDecoder(reader)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || string(raw) == "null" {
			return nil
		}
		fields[key] = raw
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil
	}
	return fields
}

var validRate = regexp.MustCompile(`^(0(\.[0-9]+)?|1(\.0+)?)$`)

func SettingsHandler(repo PatrimonyRepo) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		ctx := r.Context()
		if r.Method == http.MethodPatch {
			fields := readObject(r.Body)
			if len(fields) == 0 {
				validationError(w, r, "Indiquez au moins un réglage.")
				return
			}
			patch := map[string]string{}
			for key, raw := range fields {
				var value string
				if json.Unmarshal(raw, &value) != nil {
					validationError(w, r, "Chaque réglage doit être une chaîne de caractères.")
					return
				}
				regime := key == "tax_regime" && (value == "ir" || value == "is")
				rate := (key == "csg_rate" || key == "vat_rate") && validRate.MatchString(value)
				if !regime && !rate {
					validationError(w, r, "Vérifiez le régime fiscal et les taux. Chaque taux doit être compris entre 0 et 1.")
					return
				}
				patch[key] = value
			}
			writer, ok := repo.(interface {
				UpsertSettings(context.Context, map[string]string) error
			})
			if !ok {
				internalFailure(w, r, errors.New("écriture groupée des réglages indisponible"))
				return
			}
			if err := writer.UpsertSettings(ctx, patch); err != nil {
				internalFailure(w, r, err)
				return
			}
		}
		settings, err := repo.GetSettings(ctx)
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		writeData(w, settings)
	}
}
