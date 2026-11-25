package jsonimage

import "strings"

// These are wire field names, not model or parameter-value allowlists. Vendor
// envelopes retain their nested options; only unknown root fields are extras.
var officialRequestFields = map[Vendor]string{
	Qwen:       "model prompt image images n size negative_prompt seed prompt_extend prompt_extend_mode enable_thinking watermark response_format stream",
	Seedream:   "model prompt image size seed output_format sequential_image_generation sequential_image_generation_options watermark background layer_decomposition guidance_scale optimize_prompt optimize_prompt_options tools response_format stream",
	Grok:       "model prompt n aspect_ratio resolution quality image images response_format stream",
	Wan:        "model input parameters stream",
	QwenNative: "model input parameters stream",
	Imagen:     "model instances parameters stream",
	Ideogram:   "model text_prompt json_prompt resolution rendering_speed enable_copyright_detection image image_weight stream",
	Flux:       "model prompt width height seed output_format disable_pup safety_tolerance user input_image input_image_2 input_image_3 input_image_4 input_image_5 input_image_6 input_image_7 input_image_8 webhook_url webhook_secret stream",
	Hunyuan:    "model Prompt NegativePrompt Resolution Num ContentImage Seed Revise Style Clarity LogoAdd LogoParam stream",
	Zhipu:      "model prompt size quality watermark_enabled user_id stream",
	MiniMax:    "model prompt aspect_ratio width height n seed prompt_optimizer response_format subject_reference stream",
	Recraft:    "model prompt n size random_seed image_format style style_id style_match controls style_reference_urls image_url strength response_format stream",
	Firefly:    "model modelId prompt numVariations seeds aspectRatio resolutionLevel referenceBlobs modelSpecificPayload stream",
	Jimeng:     "model req_key prompt seed width height size force_single image_urls binary_data_base64 scale min_ratio max_ratio callback_url return_url logo_info aigc_meta stream",
	Stability:  "model prompt negative_prompt image subject_image init_image background_reference light_reference style_image mask aspect_ratio seed output_format style_preset strength cfg_scale mode grow_mask left right up down creativity control_strength fidelity search_prompt select_prompt background_prompt foreground_prompt preserve_original_subject keep_original_background original_background_depth light_source_direction light_source_strength subject_origin subject_position stream response_format",
}

func (v Vendor) officialRequestField(name string) bool {
	return strings.Contains(" "+officialRequestFields[v]+" ", " "+name+" ")
}
