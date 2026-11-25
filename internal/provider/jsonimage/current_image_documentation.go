package jsonimage

import (
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func (v Vendor) appendCurrentImageDocumentation(d *publicplugin.Documentation, client bool, base string, headers map[string]string) {
	if v == MiniMax {
		link := publicplugin.DocLink{Label: "MiniMax 官方人物参考图", URL: "https://platform.minimax.io/docs/api-reference/image-generation-i2i"}
		d.Links = append(d.Links, link)
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "edit", Label: "人物参考图", Fields: []publicplugin.DocField{
			{Name: "接口", Value: "POST " + base + "/image_generation，与文生图共用地址。"},
			{Name: "subject_reference[]", Value: "每项含 type 和 image_file；当前 type=character（人物），image_file 为图片 URL 或 Data URL。平台将图片保存为素材，专属非媒体选项进入中间态扩展。"},
			{Name: "转换范围", Value: "其他协议的源图可转换为人物参考；不代表支持任意像素编辑或蒙版修复。跨协议只转换参考图和公共字段，支持能力由上游决定。"},
		}, Links: []publicplugin.DocLink{link}})
		model := "image-01"
		if client {
			model = "image-pro"
		}
		d.Examples = append(d.Examples, publicplugin.DocExample{ID: "edit", Label: "人物参考图", Request: publicplugin.DocRequest{Endpoint: base + "/image_generation", Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{"model": model, "prompt": "人物坐在图书馆窗边", "subject_reference": []any{map[string]any{"type": "character", "image_file": "https://your-image-host.example/portrait.png"}}, "aspect_ratio": "3:2", "n": 1}}}, Response: d.Examples[0].Response, ResponseNote: "人物图先保存到平台素材；同协议保留 type 和其他非媒体选项，再用已保存的图调用上游。"})
	}
	if v == Zhipu {
		d.Links = append(d.Links, publicplugin.DocLink{Label: "智谱官方异步生图", URL: "https://docs.bigmodel.cn/api-reference/模型-api/图像生成异步"}, publicplugin.DocLink{Label: "智谱官方查询异步结果", URL: "https://docs.bigmodel.cn/api-reference/模型-api/查询异步结果"})
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: "async", Label: "异步图片生成", Fields: []publicplugin.DocField{
			{Name: "提交", Value: "POST " + base + ZhipuAsyncPath + "；请求字段与同步生图相同，当前官方 GLM-Image 提供此能力。返回 id、request_id、task_status。"},
			{Name: "查询", Value: "GET " + base + "/async-result/{id}，Authorization 与提交相同。PROCESSING 继续查询，SUCCESS 读取 image_result[].url，FAIL 表示失败。"},
			{Name: "渠道选择", Value: "渠道凭据 JSON 可配置 {\"api_key\":\"YOUR_PROVIDER_KEY\",\"headers\":{\"X-Media2API-Zhipu-Async\":\"enable\"} }，选择智谱异步上游；默认同步。该平台设置不会传给供应商。调用方选同步或异步入口，与渠道选择相互独立。"},
			{Name: "任务恢复", Value: "平台持久化上游任务 ID。查询返回已保存的平台图片；未知结果不会自动重复提交。平台查询须使用同一租户、Key 和协议。"},
		}, Links: d.Links})
		model := "glm-image"
		if client {
			model = "image-pro"
		}
		d.Examples = append(d.Examples, publicplugin.DocExample{ID: "async", Label: "异步图片生成", Request: publicplugin.DocRequest{Endpoint: base + ZhipuAsyncPath, Headers: headers, Body: publicplugin.DocBody{Kind: "json", Payload: map[string]any{"model": model, "prompt": "一只蓝色陶瓷杯", "size": "1280x1280", "quality": "hd"}}}, Response: map[string]any{"id": "RETURNED_TASK_ID", "task_status": "PROCESSING", "request_id": "REQUEST_ID"}, ResponseNote: "使用 GET /async-result/RETURNED_TASK_ID 查询；平台入口返回平台任务 ID。"})
	}
	if v != Stability {
		return
	}
	d.Overview = append(d.Overview, publicplugin.DocField{Name: "模型与操作", Value: "渠道上游模型填 core、ultra、sd3 或 edit/inpaint、upscale/creative 等操作路径。平台入口可保持官方路径，使用 X-Media2API-Model 选择对外模型；未填写则取路径末段。SD3 请求体 model 是官方引擎名，独立保留。"}, publicplugin.DocField{Name: "蒙版", Value: "Stability 的 mask 为亮度蒙版，白色区域可编辑；进入中间态时记录 luminance/one。OpenAI 的 alpha/zero 蒙版不能直接等同，目前跨这种语义时省略并记录。"})
	operations := []struct{ path, label, fields string }{
		{"generate/ultra", "Ultra 图生图", "prompt, negative_prompt, aspect_ratio, seed, style_preset, strength, output_format"},
		{"generate/sd3", "SD3 图生图", "prompt, mode, model, strength, aspect_ratio, negative_prompt, seed, style_preset, cfg_scale, output_format"},
		{"edit/inpaint", "蒙版修复", "prompt, negative_prompt, grow_mask, seed, style_preset, output_format"},
		{"edit/erase", "蒙版擦除", "grow_mask, seed, output_format"},
		{"edit/outpaint", "扩图", "left, right, up, down, creativity, prompt, seed, style_preset, output_format"},
		{"edit/search-and-replace", "搜索并替换", "prompt, search_prompt, negative_prompt, grow_mask, seed, style_preset, output_format"},
		{"edit/search-and-recolor", "搜索并改色", "prompt, select_prompt, negative_prompt, grow_mask, seed, style_preset, output_format"},
		{"edit/remove-background", "移除背景", "output_format"},
		{"edit/replace-background-and-relight", "换背景与重打光", "background_prompt, foreground_prompt, negative_prompt, preserve_original_subject, original_background_depth, keep_original_background, light_source_direction, light_source_strength, seed, output_format"},
		{"upscale/fast", "快速放大", "output_format"},
		{"upscale/conservative", "保守放大", "prompt, negative_prompt, seed, creativity, output_format"},
		{"upscale/creative", "创意放大", "prompt, negative_prompt, seed, creativity, style_preset, output_format"},
		{"control/sketch", "草图控制", "prompt, control_strength, negative_prompt, seed, style_preset, output_format"},
		{"control/structure", "结构控制", "prompt, control_strength, negative_prompt, seed, style_preset, output_format"},
		{"control/style", "风格控制", "prompt, negative_prompt, aspect_ratio, fidelity, seed, style_preset, output_format"},
		{"control/style-transfer", "风格迁移", "prompt, negative_prompt, seed, style_strength, composition_fidelity, change_strength, output_format"},
	}
	for _, op := range operations {
		endpoint := base + "/stable-image/" + op.path
		fields := []publicplugin.DocField{{Name: "接口", Value: "POST " + endpoint + "，multipart/form-data。"}, {Name: "图片文件", Value: strings.Join(stabilityOperations[op.path], ", ") + "；所有文件均经过平台素材保存。是否必填及范围由上游检查。"}, {Name: "表单字段", Value: op.fields + "。同协议保留显式 false、0、空值和扩展；跨协议无对应项省略。"}}
		response := d.Examples[0].Response
		note := "按 Accept 返回已保存的图片；原生专属字段不会混入其他协议。"
		if StabilityAsync(op.path) {
			query := "/results/{id}"
			if op.path == "upscale/creative" {
				query = "/stable-image/upscale/creative/result/{id}"
			}
			fields = append(fields, publicplugin.DocField{Name: "异步结果", Value: "提交返回 id；GET " + base + query + "。202 处理中，200 完成；继续使用相同认证和 Accept。"})
			response = map[string]any{"id": "RETURNED_TASK_ID"}
			note = "保存任务 ID 并查询，避免重复提交。"
		}
		id := strings.ReplaceAll(op.path, "/", "-")
		d.Operations = append(d.Operations, publicplugin.DocOperation{ID: id, Label: op.label, Fields: fields, Links: d.Links})
		body := publicplugin.DocBody{Kind: "multipart", Fields: map[string]any{"output_format": "png"}}
		if stabilityPrompt(op.path) {
			body.Fields["prompt"] = "将原图转换为水彩插画"
		}
		if op.path == "generate/sd3" {
			body.Fields["mode"], body.Fields["model"], body.Fields["strength"] = "image-to-image", "sd3.5-large", 0.7
		}
		if op.path == "generate/ultra" {
			body.Fields["strength"] = 0.7
		}
		if op.path == "edit/search-and-replace" {
			body.Fields["search_prompt"] = "杯子"
		}
		if op.path == "edit/search-and-recolor" {
			body.Fields["select_prompt"] = "杯子"
		}
		if op.path == "edit/outpaint" {
			body.Fields["left"] = 256
		}
		if op.path == "edit/replace-background-and-relight" {
			body.Fields["background_prompt"] = "阳光下的花园"
		}
		for _, field := range stabilityOperations[op.path] {
			body.Files = append(body.Files, publicplugin.DocFile{Field: field, File: "./" + field + ".png", MimeType: "image/png"})
		}
		h := map[string]string{}
		for key, value := range headers {
			h[key] = value
		}
		if client {
			h["X-Media2API-Model"] = "image-pro"
		}
		d.Examples = append(d.Examples, publicplugin.DocExample{ID: id, Label: op.label, Request: publicplugin.DocRequest{Endpoint: endpoint, Headers: h, Body: body}, Response: response, ResponseNote: note})
	}
}
