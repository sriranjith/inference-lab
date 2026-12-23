const admin = '/api/admin';
const models = admin + '/models';
const openAI = admin + '/providers/openai';

async function checkResponse(response) {
  if (response.ok) return response;
  const body = await response.json().catch(() => null);
  throw new Error(body?.error?.message || 'Request failed (' + response.status + ')');
}

async function request(path, options) {
  return checkResponse(await fetch(path, options));
}

async function json(path, {method = 'GET', body, signal} = {}) {
  const options = {method, signal};
  if (body !== undefined) {
    options.headers = {'Content-Type': 'application/json'};
    options.body = JSON.stringify(body);
  }
  return (await request(path, options)).json();
}

export function modelRequest(id, suffix = '', options) {
  return json(models + '/' + encodeURIComponent(id) + suffix, options);
}

export const api = {
  catalog: signal => json('/api/catalog/models', {signal}),
  profiles: signal => json(admin + '/runtime-profiles', {signal}),
  capacity: signal => json(admin + '/capacity', {signal}),
  gatewayMetrics: signal => json(admin + '/gateway/metrics', {signal}),
  gatewayRoutingMetrics: signal => json(admin + '/gateway/routing-metrics', {signal}),
  gatewayRoutes: signal => json(admin + '/gateway/routes', {signal}),
  saveGatewayRoutes: body => json(admin + '/gateway/routes', {method:'PUT', body}),
  gatewayClients: signal => json(admin + '/gateway/clients', {signal}),
  gatewayClientCreate: body => json(admin + '/gateway/clients', {method:'POST', body}),
  gatewayClientUpdate: (id, body) => json(admin + '/gateway/clients/' + encodeURIComponent(id), {method:'PUT', body}),
  gatewayClientRotate: id => json(admin + '/gateway/clients/' + encodeURIComponent(id) + '/rotate', {method:'POST'}),
  gatewayClientRevoke: id => json(admin + '/gateway/clients/' + encodeURIComponent(id), {method:'DELETE'}),
  kubernetes: (type, cursor, signal) => json(admin + '/kubernetes/' + encodeURIComponent(type) + (cursor ? '?continue=' + encodeURIComponent(cursor) : ''), {signal}),
  benchmarks: signal => json(admin + '/benchmarks', {signal}),
  benchmark: (body, signal) => json(admin + '/benchmarks', {method: 'POST', body, signal}),
  guideExperiments: signal => json(admin + '/guidellm', {signal}),
  createGuideExperiment: body => json(admin + '/guidellm', {method: 'POST', body}),
  deleteGuideExperiment: id => json(admin + '/guidellm/' + encodeURIComponent(id), {method: 'DELETE'}),
  guideResult: (id, index, signal) => json(admin + '/guidellm/' + encodeURIComponent(id) + '/results/' + index, {signal}),
  register: body => json(models, {method: 'POST', body}),
  openAISettings: signal => json(openAI, {signal}),
  saveOpenAISettings: body => json(openAI, {method: 'PATCH', body}),
  removeOpenAIKey: () => json(openAI, {method: 'DELETE'}),
};

export async function streamCompletion(model, prompt, onContent, apiKey, signal, onRouting) {
  const response = await request('/v1/chat/completions', {
    method: 'POST',
    signal,
    headers: {'Content-Type': 'application/json', 'Authorization': 'Bearer ' + apiKey},
    body: JSON.stringify({
      model,
      messages: [{role: 'user', content: prompt}],
      max_tokens: 128,
      stream: true,
    }),
  });

  onRouting?.({route: response.headers.get('X-Inference-Route'), target: response.headers.get('X-Inference-Target'), signal: response.headers.get('X-Inference-Routing-Signal')});

  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = '';
  function readLine(line) {
    if (!line.startsWith('data:')) return false;
    const data = line.slice(5).trim();
    if (data === '[DONE]') return true;
    if (!data) return false;
    const chunk = JSON.parse(data);
    if (chunk.error) throw new Error(chunk.error.message || 'Inference failed');
    const delta = chunk.choices?.[0]?.delta;
    const content = delta?.content || delta?.refusal;
    if (content) onContent(content);
    return false;
  }

  try {
    while (true) {
      const {value, done} = await reader.read();
      if (done) {
        if (readLine(buffer)) return;
        throw new Error('Model response interrupted');
      }
      buffer += value;
      const lines = buffer.split('\n');
      buffer = lines.pop();
      for (const line of lines) {
        if (readLine(line)) return;
      }
    }
  } finally {
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
