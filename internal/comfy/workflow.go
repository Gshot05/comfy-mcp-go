package comfy

import (
	"bytes"
	"encoding/json"
	"fmt"
)

const ImageOutputNode = "7"

type WorkflowParams struct {
	Prompt         string
	NegativePrompt string
	Width          int
	Height         int
	Steps          int
	CFG            float64
	Seed           int64
}

func PrepareWorkflow(template []byte, params WorkflowParams) (json.RawMessage, error) {
	var workflow map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimPrefix(template, []byte("\xef\xbb\xbf")), &workflow); err != nil {
		return nil, fmt.Errorf("decode workflow: %w", err)
	}

	patches := []struct {
		id     string
		class  string
		inputs map[string]any
	}{
		{"10", "CLIPTextEncode", map[string]any{"text": "score_9, score_8_up, score_7_up, " + params.Prompt}},
		{"11", "CLIPTextEncode", map[string]any{"text": params.NegativePrompt}},
		{"12", "KSampler", map[string]any{"seed": params.Seed, "steps": params.Steps, "cfg": params.CFG}},
		{"13", "EmptyLatentImage", map[string]any{"width": params.Width, "height": params.Height, "batch_size": 1}},
		{ImageOutputNode, "SaveImage", map[string]any{"filename_prefix": "qwen_generated"}},
	}
	for _, patch := range patches {
		var node map[string]json.RawMessage
		if err := json.Unmarshal(workflow[patch.id], &node); err != nil || node == nil {
			return nil, fmt.Errorf("missing or invalid workflow node %q", patch.id)
		}
		var class string
		if err := json.Unmarshal(node["class_type"], &class); err != nil || class != patch.class {
			return nil, fmt.Errorf("workflow node %q must be %s", patch.id, patch.class)
		}
		var inputs map[string]json.RawMessage
		if err := json.Unmarshal(node["inputs"], &inputs); err != nil || inputs == nil {
			return nil, fmt.Errorf("missing or invalid inputs for workflow node %q", patch.id)
		}
		for key, value := range patch.inputs {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, fmt.Errorf("encode workflow node %q input %q: %w", patch.id, key, err)
			}
			inputs[key] = encoded
		}
		encodedInputs, err := json.Marshal(inputs)
		if err != nil {
			return nil, fmt.Errorf("encode inputs for workflow node %q: %w", patch.id, err)
		}
		node["inputs"] = encodedInputs
		encodedNode, err := json.Marshal(node)
		if err != nil {
			return nil, fmt.Errorf("encode workflow node %q: %w", patch.id, err)
		}
		workflow[patch.id] = encodedNode
	}
	return json.Marshal(workflow)
}
