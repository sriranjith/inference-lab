const admin = '/api/admin';
const models = admin + '/models';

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
  benchmarks: () => json(admin + '/benchmarks'),
  benchmark: body => json(admin + '/benchmarks', {method: 'POST', body}),
  register: body => json(models, {method: 'POST', body}),
};

export async function streamCompletion(model, prompt, onContent) {
  const response = await request('/v1/chat/completions', {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({
      model,
      messages: [{role: 'user', content: prompt}],
      max_tokens: 128,
      stream: true,
    }),
  });

  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = '';
  function readLine(line) {
    if (!line.startsWith('data:')) return false;
    const data = line.slice(5).trim();
    if (data === '[DONE]') return true;
    if (!data) return false;
    const chunk = JSON.parse(data);
    if (chunk.error) throw new Error(chunk.error.message || 'Inference failed');
    const content = chunk.choices?.[0]?.delta?.content;
    if (content) onContent(content);
    return false;
  }

  try {
    while (true) {
      const {value, done} = await reader.read();
      if (done) {
        readLine(buffer);
        return;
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
