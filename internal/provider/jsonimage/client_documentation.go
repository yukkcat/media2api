package jsonimage

import (
	"slices"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func (v Vendor) ClientDocumentation() *publicplugin.Documentation {
	d := v.parameterDocumentation(v.clientDocumentation())
	normalizeClientGenerationPath(d, v)
	return d
}

func (v Vendor) clientDocumentation() *publicplugin.Documentation {
	if v.creative() {
		return v.creativeDocumentation(true)
	}
	if v.imageAPI() {
		return v.imageAPIDocumentation(true)
	}
	if v == Jimeng {
		return jimengDocumentation(true)
	}
	if v.structured() {
		return v.structuredDocumentation(true)
	}
	d := v.protocolDocumentation()
	d.Summary = "使用本协议调用 Media2API，经统一图片中间态转换到渠道所选协议。"
	d.Overview = []publicplugin.DocField{
		{Name: "调用地址", Value: "https://your-media2api.example.com" + v.ClientPrefix()},
		{Name: "接入 Key", Value: "创建或编辑 Key 时允许本格式；使用平台 Key 和对外模型 ID。渠道独立选择实际供应商协议。"},
		{Name: "转换规则", Value: "所有请求进入同一图片中间态。通用字段跨协议转换；本协议扩展保存在中间态，调用同协议时还原，其他协议无对应字段时省略。"},
		{Name: "范围", Value: "同步图片生成、参考图编辑；SSE 和异步供应商任务尚未接入。使用 URL 或 Base64 Data URI 输入，输出支持 url / b64_json。"},
	}
	d.Overview = append(v.interfaceDocumentation(), d.Overview...)
	if v == Qwen {
		d.Overview = append(d.Overview, publicplugin.DocField{Name: "千问接口", Value: "此入口采用 OpenAI 兼容的千问 Images 格式，支持千问扩展参数。DashScope 原生格式请选“千问 · DashScope 原生”；不要向本地址发送 input.messages + parameters。"})
	}
	for i := range d.Operations {
		for j := range d.Operations[i].Fields {
			f := &d.Operations[i].Fields[j]
			switch f.Name {
			case "请求地址":
				path := "/images/generations"
				if v == Grok && d.Operations[i].ID == "edit" {
					path = "/images/edits"
				}
				f.Value = "POST " + v.ClientPrefix() + path
			case "请求头":
				f.Value = "Authorization: Bearer <平台接入 Key>；Content-Type: application/json。每次 POST 都会创建新的图片任务；提交超时后可根据任务 ID 查询已接受的任务。"
			case "model":
				f.Value = "必填 string，平台对外模型 ID；由路由和渠道模型映射选择真正的上游模型。"
			case "response_format":
				f.Value = "url / b64_json，默认 url；平台从已验证、已保存的图片产物生成对应响应，不直接转发供应商临时链接。"
			}
		}
	}
	for i := range d.Examples {
		e := &d.Examples[i]
		e.Description = "调用 Media2API：替换平台地址、接入 Key 和对外模型 ID。参考模型仅帮助填写参数；图片使用公开 HTTPS 地址或 Base64 Data URI。"
		e.Bindings = slices.DeleteFunc(e.Bindings, func(b publicplugin.DocBinding) bool { return b.Source == "model" })
		path := "/images/generations"
		if v == Grok && i > 0 {
			path = "/images/edits"
		}
		e.Request.Endpoint = "https://your-media2api.example.com" + v.ClientPrefix() + path
		e.Request.Headers["Authorization"] = "Bearer YOUR_MEDIA2API_KEY"
		e.Request.Body.Payload["model"] = "your-public-image-model"
		e.ResponseNote = "响应来自已保存的图片产物。同协议保留供应商非媒体元数据；跨协议按中间态重建本协议响应。"
	}
	return d
}
