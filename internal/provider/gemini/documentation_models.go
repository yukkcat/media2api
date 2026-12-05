package gemini

// This documentation snapshot is not a routing allowlist. Runtime capability
// planning remains owned by the provider implementation.
type documentationModel struct {
	id, name         string
	sizes, ratios    []string
	references, note string
}

var commonDocumentationRatios = []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"}
var flashDocumentationRatios = []string{"1:1", "1:4", "1:8", "2:3", "3:2", "3:4", "4:1", "4:3", "4:5", "5:4", "8:1", "9:16", "16:9", "21:9"}
var documentationModels = []documentationModel{
	{id: "gemini-3.1-flash-image", name: "Nano Banana 2", sizes: []string{"512", "1K", "2K", "4K"}, ratios: flashDocumentationRatios, references: "最多 14 张参考图（官方区分最多 10 张对象参考与 4 张角色参考），并支持 PDF 文档与视频多模态上下文输入。"},
	{id: "gemini-3-pro-image", name: "Nano Banana Pro", sizes: []string{"1K", "2K", "4K"}, ratios: commonDocumentationRatios, references: "最多 14 张参考图，并支持 PDF 文档与视频多模态上下文输入；高保真对象、人物和风格参考另有各自限制，见官方文档。"},
	{id: "gemini-3.1-flash-lite-image", name: "Nano Banana 2 Lite", sizes: []string{"1K"}, ratios: commonDocumentationRatios, references: "官方不推荐复杂的多参考图或连续多轮编辑。", note: "官方正文明确仅支持 1K，但尺寸表另列 512 与额外比例，存在不一致。这里仅提供正文确认的 1K 与常见比例。"},
	{id: "gemini-2.5-flash-image", name: "Nano Banana", ratios: commonDocumentationRatios, references: "官方建议最多 3 张输入图以获得较好效果；不是统一的 14 张保证。", note: "固定约 1K 输出，不提供 imageSize；实际像素随宽高比变化。"},
}

// Columns are the official 512 / 1K / 2K / 4K documentation values.
var modernDocumentationDimensions = map[string][4]string{
	"1:1":  {"512x512", "1024x1024", "2048x2048", "4096x4096"},
	"1:4":  {"256x1024", "512x2048", "1024x4096", "2048x8192"},
	"1:8":  {"192x1536", "384x3072", "768x6144", "1536x12288"},
	"2:3":  {"424x632", "848x1264", "1696x2528", "3392x5056"},
	"3:2":  {"632x424", "1264x848", "2528x1696", "5056x3392"},
	"3:4":  {"448x600", "896x1200", "1792x2400", "3584x4800"},
	"4:1":  {"1024x256", "2048x512", "4096x1024", "8192x2048"},
	"4:3":  {"600x448", "1200x896", "2400x1792", "4800x3584"},
	"4:5":  {"464x576", "928x1152", "1856x2304", "3712x4608"},
	"5:4":  {"576x464", "1152x928", "2304x1856", "4608x3712"},
	"8:1":  {"1536x192", "3072x384", "6144x768", "12288x1536"},
	"9:16": {"384x688", "768x1376", "1536x2752", "3072x5504"},
	"16:9": {"688x384", "1376x768", "2752x1536", "5504x3072"},
	"21:9": {"792x168", "1584x672", "3168x1344", "6336x2688"},
}
var legacyDocumentationDimensions = map[string]string{
	"1:1": "1024x1024", "2:3": "832x1248", "3:2": "1248x832", "3:4": "864x1184", "4:3": "1184x864",
	"4:5": "896x1152", "5:4": "1152x896", "9:16": "768x1344", "16:9": "1344x768", "21:9": "1536x672",
}
