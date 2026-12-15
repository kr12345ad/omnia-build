package recipe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ExportVersion is the schema version written to exported packs and read by
// import. Single-recipe exports are a bare Recipe object.
const ExportVersion = 1

// ExportRecipe validates and normalizes r, then returns an indented JSON
// object. The result is capped at MaxRecipeJSONBytes.
func ExportRecipe(r Recipe) ([]byte, error) {
	norm, err := Normalize(r)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal recipe: %w", err)
	}
	data = append(data, '\n')
	if len(data) > MaxRecipeJSONBytes {
		return nil, fmt.Errorf("%w: recipe JSON exceeds %d bytes", ErrTooLarge, MaxRecipeJSONBytes)
	}
	return data, nil
}

// ExportPack normalizes 1..MaxPackRecipes recipes and returns an indented JSON
// Pack. The result is capped at MaxPackBytes.
func ExportPack(recipes []Recipe) ([]byte, error) {
	if len(recipes) == 0 {
		return nil, fmt.Errorf("%w: pack is empty", ErrInvalid)
	}
	if len(recipes) > MaxPackRecipes {
		return nil, fmt.Errorf("%w: pack exceeds %d recipes", ErrTooLarge, MaxPackRecipes)
	}
	pack := Pack{Version: ExportVersion, Recipes: make([]Recipe, 0, len(recipes))}
	for i, r := range recipes {
		norm, err := Normalize(r)
		if err != nil {
			return nil, fmt.Errorf("recipe %d: %w", i+1, err)
		}
		pack.Recipes = append(pack.Recipes, norm)
	}
	data, err := json.MarshalIndent(pack, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal pack: %w", err)
	}
	data = append(data, '\n')
	if len(data) > MaxPackBytes {
		return nil, fmt.Errorf("%w: pack JSON exceeds %d bytes", ErrTooLarge, MaxPackBytes)
	}
	return data, nil
}

// ImportJSON parses and validates a single exported recipe or a versioned
// pack. Every recipe is normalized; any invalid recipe, empty pack, wrong
// version or size over the caps rejects the whole input. ImportJSON does not
// touch storage; see Store.Import.
func ImportJSON(data []byte) ([]Recipe, error) {
	if len(data) > MaxPackBytes {
		return nil, fmt.Errorf("%w: input exceeds %d bytes", ErrTooLarge, MaxPackBytes)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrInvalid)
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: input must be a JSON object", ErrInvalid)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	rawRecipes, isPack := object["recipes"]
	if !isPack {
		if len(trimmed) > MaxRecipeJSONBytes {
			return nil, fmt.Errorf("%w: recipe JSON exceeds %d bytes", ErrTooLarge, MaxRecipeJSONBytes)
		}
		r, err := decodeImportedRecipe(trimmed)
		if err != nil {
			return nil, err
		}
		return []Recipe{r}, nil
	}

	version := 0
	rawVersion, hasVersion := object["version"]
	if !hasVersion {
		return nil, fmt.Errorf("%w: pack version is required", ErrUnsupportedVersion)
	}
	if err := json.Unmarshal(rawVersion, &version); err != nil || version != ExportVersion {
		return nil, fmt.Errorf("%w: pack version %s is not supported", ErrUnsupportedVersion, strings.TrimSpace(string(rawVersion)))
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(rawRecipes, &entries); err != nil {
		return nil, fmt.Errorf("%w: pack recipes: %v", ErrInvalid, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: pack is empty", ErrInvalid)
	}
	if len(entries) > MaxPackRecipes {
		return nil, fmt.Errorf("%w: pack exceeds %d recipes", ErrTooLarge, MaxPackRecipes)
	}
	out := make([]Recipe, 0, len(entries))
	for i, raw := range entries {
		r, err := decodeImportedRecipe(raw)
		if err != nil {
			return nil, fmt.Errorf("pack recipe %d: %w", i+1, err)
		}
		out = append(out, r)
	}
	return out, nil
}

func decodeImportedRecipe(raw []byte) (Recipe, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > MaxRecipeJSONBytes {
		return Recipe{}, fmt.Errorf("%w: recipe JSON exceeds %d bytes", ErrTooLarge, MaxRecipeJSONBytes)
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Recipe{}, fmt.Errorf("%w: recipe must be a JSON object", ErrInvalid)
	}
	var r Recipe
	if err := json.Unmarshal(trimmed, &r); err != nil {
		return Recipe{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	norm, err := Normalize(r)
	if err != nil {
		return Recipe{}, err
	}
	return norm, nil
}

// Import parses data with ImportJSON and adds every recipe atomically. Each
// imported recipe receives a fresh ID, Source becomes imported, and any source
// session provenance is cleared. Colliding names receive a numeric suffix and
// are counted in ImportResult.Renamed. Import fails without writing if any
// recipe is invalid or the store would exceed MaxRecipes.
func (s *Store) Import(data []byte) (ImportResult, error) {
	parsed, err := ImportJSON(data)
	if err != nil {
		return ImportResult{}, err
	}
	now := s.now().UTC()
	var result ImportResult
	err = s.withLocked(func(st *recipeState) error {
		if len(st.list)+len(parsed) > MaxRecipes {
			return fmt.Errorf("%w: import would store %d recipes (limit %d)", ErrLimit, len(st.list)+len(parsed), MaxRecipes)
		}
		added := make([]Recipe, 0, len(parsed))
		renamed := 0
		taken := func(name string) bool {
			if st.nameTaken(name, "") {
				return true
			}
			for _, r := range added {
				if strings.EqualFold(r.Name, name) {
					return true
				}
			}
			return false
		}
		for _, src := range parsed {
			r := cloneRecipe(src)
			id := s.newID()
			for {
				if _, exists := st.index[id]; !exists {
					unique := true
					for _, a := range added {
						if a.ID == id {
							unique = false
							break
						}
					}
					if unique {
						break
					}
				}
				id = s.newID()
			}
			r.ID = id
			if newName := uniqueName(r.Name, taken); newName != r.Name {
				r.Name = newName
				renamed++
			}
			r.Source = SourceImported
			r.SourceSessionID = ""
			if r.CreatedAt.IsZero() || r.CreatedAt.After(now) {
				r.CreatedAt = now
			}
			r.UpdatedAt = now
			norm, err := Normalize(r)
			if err != nil {
				return fmt.Errorf("import recipe %q: %w", src.Name, err)
			}
			added = append(added, norm)
		}
		st.list = append(st.list, added...)
		st.rebuild()
		result = ImportResult{Recipes: make([]Recipe, 0, len(added)), Renamed: renamed}
		for _, r := range added {
			result.Recipes = append(result.Recipes, cloneRecipe(r))
		}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}
	return result, nil
}
