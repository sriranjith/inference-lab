package platform

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

func modelSpec(m model) map[string]interface{} {
	if m.OpenAIModel != "" {
		return map[string]interface{}{"name": m.Name, "description": m.Description, "openAIModel": m.OpenAIModel}
	}
	return map[string]interface{}{"name": m.Name, "repository": m.Repository, "quantization": m.Quantization, "image": m.Image, "runtime": m.Runtime, "description": m.Description}
}
func modelResource(m model, ns string) *unstructured.Unstructured {
	return newResource("Model", m.ID, ns, modelSpec(m))
}
func modelFromResource(obj *unstructured.Unstructured) model {
	get := func(k string) string { v, _, _ := unstructured.NestedString(obj.Object, "spec", k); return v }
	return model{ID: obj.GetName(), Name: get("name"), Repository: get("repository"), Quantization: get("quantization"), Image: get("image"), Runtime: get("runtime"), Description: get("description"), OpenAIModel: get("openAIModel")}
}
