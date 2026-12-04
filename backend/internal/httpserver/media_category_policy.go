package httpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xforee/nas-tools/backend/internal/backuprestore"
	"github.com/0xforee/nas-tools/backend/internal/config"
	"gopkg.in/yaml.v3"
)

const categoryFileLimit = 1 << 20

// JSON clients can escape each byte of a YAML document as a Unicode escape.
const categoryRequestLimit = 6*categoryFileLimit + 8192

func categoryKind(title string) string {
	switch title {
	case "电影":
		return "movie"
	case "电视剧":
		return "tv"
	default:
		return "anime"
	}
}

func (api mediaCategoryAPI) activeCategory() (string, error) {
	snapshot, err := api.config.Snapshot()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(text(objectValue(snapshot["media"])["category"])), nil
}

func (api mediaCategoryAPI) policyPath(name string) (string, error) {
	file := name + ".yaml"
	if name == "" || !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || strings.ContainsAny(name, "/\\:\x00") ||
		strings.EqualFold(name, "config") || strings.EqualFold(file, filepath.Base(api.configPath)) {
		return "", errCategoryName
	}
	return filepath.Join(filepath.Dir(api.configPath), file), nil
}

func readPolicyFile(path string, main os.FileInfo) ([]byte, os.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || main != nil && os.SameFile(main, info) {
		return nil, 0, errCategoryName
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, info) {
		return nil, 0, errCategoryName
	}
	content, err := io.ReadAll(io.LimitReader(f, categoryFileLimit+1))
	if len(content) > categoryFileLimit {
		return nil, 0, errors.New("分类配置超过 1 MiB")
	}
	return content, info.Mode().Perm(), err
}

// Only a missing active policy can inherit the packaged default.
func (api mediaCategoryAPI) policyFile(name string, fallback bool) ([]byte, os.FileMode, error) {
	path, err := api.policyPath(name)
	if err != nil {
		return nil, 0, err
	}
	main, err := os.Stat(api.configPath)
	if err != nil {
		return nil, 0, err
	}
	content, mode, err := readPolicyFile(path, main)
	if errors.Is(err, os.ErrNotExist) && fallback && api.defaultPath != "" {
		content, _, err = readPolicyFile(api.defaultPath, main)
		mode = 0600
	}
	return content, mode, err
}

func validateCategoryPolicy(content []byte) error {
	if len(content) > categoryFileLimit {
		return errors.New("分类配置超过 1 MiB")
	}
	// Decode into a mapping as well to catch duplicate keys before publication.
	var mapping map[string]any
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	err := decoder.Decode(&mapping)
	if err == io.EOF {
		return nil
	}
	if err != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("分类配置应为一份 YAML 映射，请检查重复键和缩进")
	}
	var root yaml.Node
	if err := yaml.Unmarshal(content, &root); err != nil {
		return err
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return errors.New("分类配置应为 YAML 映射")
	}
	known := false
	entries := root.Content[0].Content
	for i := 0; i < len(entries); i += 2 {
		switch entries[i].Value {
		case "movie", "tv", "anime":
			known = true
		default:
			continue // Legacy files may declare shared YAML anchors at the top level.
		}
		if err := validateCategorySection(entries[i+1]); err != nil {
			return err
		}
	}
	if !known && len(mapping) > 0 {
		return errors.New("分类配置应包含 movie、tv 或 anime")
	}
	return nil
}

func validateCategorySection(node *yaml.Node) error {
	section, err := categoryNode(node)
	if err != nil || section.Tag != "!!null" && section.Kind != yaml.MappingNode {
		return errors.New("movie、tv 和 anime 下应填写分类名称和条件")
	}
	for j := 0; j < len(section.Content); j += 2 {
		name := section.Content[j].Value
		if name == "" || name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:\x00") {
			return errors.New("分类名称应为单个目录名")
		}
		conditions, err := categoryNode(section.Content[j+1])
		if err != nil || conditions.Tag != "!!null" && conditions.Kind != yaml.MappingNode {
			return errors.New("分类条件应为键值对")
		}
		for k := 1; k < len(conditions.Content); k += 2 {
			value, err := categoryNode(conditions.Content[k])
			if err != nil || value.Kind != yaml.ScalarNode || value.Tag != "!!null" && value.Tag != "!!str" {
				return errors.New("分类条件值应为文本，数字编号请加引号")
			}
		}
	}
	return nil
}

type categoryInput struct {
	Type     string          `json:"type"`
	ID       json.RawMessage `json:"id"`
	Value    json.RawMessage `json:"value"`
	Name     *string         `json:"category_name"`
	Content  *string         `json:"config"`
	Revision string          `json:"revision"`
	Info     map[string]any  `json:"info"`
}

func classicCategoryCommand(op string) bool {
	return op == "get_categories" || op == "get_category_config" || op == "update_category_config"
}

func categoryRevision(content []byte) string { return fmt.Sprintf("%x", sha256.Sum256(content)) }

func (api mediaCategoryAPI) policyAction(ctx context.Context, op string, in categoryInput) (map[string]any, error) {
	if op == "get_categories" || op == "match" {
		root, err := api.load()
		if err != nil {
			return nil, errors.New("无法读取当前分类配置")
		}
		kind := categoryKind(in.Type)
		if op == "match" {
			name, err := matchMediaCategory(root, kind, in.Info)
			return map[string]any{"category": name}, err
		}
		return map[string]any{"category": categoryNames(root, kind), "id": in.ID, "value": in.Value}, nil
	}
	if op == "select" || op == "update_category_config" {
		release, err := holdVolumeReceiver(ctx, api.configPath, "media-category-editor", ".nastool-media-category.lock")
		if err != nil {
			return nil, errors.New("分类配置正在使用或无法锁定")
		}
		defer release()
	}
	active, err := api.activeCategory()
	if err != nil {
		return nil, errors.New("无法读取当前策略名称")
	}
	name := active
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	if op == "get_category_config" && in.Name == nil || op == "select" && in.Name == nil {
		return nil, errors.New("请输入二级分类策略名称")
	}
	if op == "current" {
		name = active
	}
	if op == "current" && active == "" {
		return map[string]any{"category_name": "", "text": ""}, nil
	}
	if op == "select" && name == "" {
		return map[string]any{"category_name": ""}, api.config.Update(map[string]any{"media.category": ""})
	}
	path, err := api.policyPath(name)
	if err != nil {
		return nil, errors.New("二级分类策略名称无效")
	}
	content, mode, err := api.policyFile(name, name == active || op == "select")
	if errors.Is(err, os.ErrNotExist) && name == active && (op == "current" || op == "update_category_config") {
		content, mode, err = nil, 0600, nil
	}
	if err != nil {
		return nil, errors.New("无法读取分类配置，请检查策略名称和模板文件")
	}
	// A named lookup must refer to a category document before showing its raw contents.
	if name != active && op == "get_category_config" {
		if err := validateCategoryPolicy(content); err != nil {
			return nil, errors.New("指定文件不是有效的分类策略")
		}
	}
	switch op {
	case "current", "get_category_config":
		return map[string]any{"category_name": name, "text": string(content), "revision": categoryRevision(content)}, nil
	case "select":
		if err := validateCategoryPolicy(content); err != nil {
			return nil, err
		}
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			if err := config.WriteAtomic(path, content, 0600); err != nil {
				return nil, errors.New("无法生成分类模板")
			}
		} else if err != nil {
			return nil, errors.New("无法读取策略文件")
		}
		return map[string]any{"category_name": name}, api.config.Update(map[string]any{"media.category": name})
	case "update_category_config":
		if name != active || in.Revision != "" && in.Revision != categoryRevision(content) {
			return nil, errors.New("策略已变化，请重新读取后保存")
		}
		if in.Content == nil {
			return nil, errors.New("缺少分类配置内容")
		}
		data := []byte(*in.Content)
		if err := validateCategoryPolicy(data); err != nil {
			return nil, err
		}
		if err := config.WriteAtomic(path, data, mode); err != nil {
			return nil, errors.New("分类配置保存失败")
		}
		return map[string]any{"msg": "保存成功", "revision": categoryRevision(data)}, nil
	default:
		return nil, errors.New("未知分类操作")
	}
}

func (api mediaCategoryAPI) categoryReply(ctx context.Context, op string, reader io.Reader) map[string]any {
	var in categoryInput
	input := &io.LimitedReader{R: reader, N: categoryRequestLimit + 1}
	decoder := json.NewDecoder(input)
	err := decoder.Decode(&in)
	if err != nil && err != io.EOF || decoder.Decode(new(any)) != io.EOF || input.N == 0 {
		return map[string]any{"code": 1, "msg": "分类请求格式错误"}
	}
	reply, err := api.policyAction(ctx, op, in)
	if err != nil {
		return map[string]any{"code": 1, "msg": err.Error()}
	}
	reply["code"] = 0
	return reply
}

func (api mediaCategoryAPI) policyHandler(auth *nativeAuthentication, op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if op == "get_categories" {
			if _, err := auth.service.VerifyToken(r.Header.Get("Authorization")); err != nil {
				writeAPIError(w, 401, 401, "请登录后查看分类")
				return
			}
		} else if !(configurationAPI{authentication: auth}).requireAdministrator(w, r) {
			return
		}
		writeJSON(w, 200, api.categoryReply(r.Context(), op, r.Body))
	}
}

func MediaCategoryCommand(ctx context.Context, path, template, op string, in io.Reader, out io.Writer) error {
	if !classicCategoryCommand(op) && op != "match" {
		return errors.New("未知分类操作")
	}
	release, err := backuprestore.HoldStartup(path)
	if err != nil {
		return err
	}
	defer release()
	api := mediaCategoryAPI{config: config.NewStore(path), configPath: path, defaultPath: template}
	return json.NewEncoder(out).Encode(api.categoryReply(ctx, op, in))
}
