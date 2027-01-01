// A scripted OpenAI-compatible model, so graders can run real chats without credentials.
import { createServer } from 'node:http';

const words = (count) => Array.from({ length: count }, (_, i) => `word${i + 1}`).join(' ');

/** What the model says to a user message. Tool calls run for real on the trial daemon. */
function answer(text) {
  if (text.includes('Where can I review the project data?')) {
    return { text: 'Open the panel beside this chat. It stays in sync with the project as you work.' };
  }
  const count = text.match(/say (\d+) words/)?.[1];
  if (count) return { text: words(Number(count)), slow: text.includes('slowly') };
  if (text.includes('run the checks')) {
    return {
      calls: [
        { command: 'echo all-good-1', description: 'Check the build' },
        {
          command: 'echo out-line; echo boom-missing-file >&2; exit 3',
          description: 'Check the tests',
        },
        { command: 'echo all-good-2', description: 'Check the docs' },
      ],
    };
  }
  return { text: 'A plain reply from the scripted model.' };
}

const contentText = (content) =>
  typeof content === 'string' ? content : (content ?? []).map((part) => part.text ?? '').join('\n');

export async function startModel() {
  const requests = [];
  const model = { requests, fail: false };
  const server = createServer(async (request, response) => {
    let body = '';
    for await (const chunk of request) body += chunk;
    const { messages = [], tools = [] } = JSON.parse(body || '{}');
    const last = messages.at(-1);
    const user = contentText(messages.findLast((message) => message.role === 'user')?.content);
    const used = Number(user.match(/use (\d+) tokens/)?.[1] ?? 100);
    const entry = {
      user,
      tools: tools.map((tool) => tool.function?.name),
      system: contentText(
        messages.find((message) => /system|developer/.test(message.role))?.content
      ),
      messages: messages.length,
    };
    requests.push(entry);
    const reply = model.fail
      ? { status: 400 }
      : last?.role === 'tool'
        ? { text: 'The checks are done: one of them failed.' }
        : answer(user);
    if (reply.status) {
      response.writeHead(reply.status, { 'Content-Type': 'application/json' });
      response.end(
        JSON.stringify({ error: { message: 'scripted refusal', type: 'invalid_request_error' } })
      );
      return;
    }
    response.writeHead(200, { 'Content-Type': 'text/event-stream' });
    const send = (delta, finish = null) =>
      response.write(
        `data: ${JSON.stringify({
          id: 'scripted',
          object: 'chat.completion.chunk',
          model: 'scripted',
          choices: [{ index: 0, delta, finish_reason: finish }],
          usage: finish
            ? { prompt_tokens: used, completion_tokens: 50, total_tokens: used + 50 }
            : undefined,
        })}\n\n`
      );
    if (reply.calls) {
      send({
        role: 'assistant',
        tool_calls: reply.calls.map((input, index) => ({
          index,
          id: `call_${requests.length}_${index}`,
          type: 'function',
          function: { name: 'bash', arguments: JSON.stringify({ ...input, timeout: 10 }) },
        })),
      });
      send({}, 'tool_calls');
    } else {
      const parts = reply.text.match(/\S+\s*/g) ?? [reply.text];
      const size = Math.ceil(parts.length / (reply.slow ? 25 : 4));
      for (let at = 0; at < parts.length; at += size) {
        send({ role: 'assistant', content: parts.slice(at, at + size).join('') });
        await new Promise((done) => setTimeout(done, reply.slow ? 200 : 10));
      }
      send({}, 'stop');
    }
    response.end('data: [DONE]\n\n');
  });
  await new Promise((done) => server.listen(0, '127.0.0.1', done));
  return Object.assign(model, {
    url: `http://127.0.0.1:${server.address().port}/v1`,
    close() {
      server.close();
      server.closeAllConnections();
    },
  });
}

export const scriptedProfile = (url) => ({
  provider: 'openai',
  model: 'gpt-4o',
  weak_model: 'gpt-4o',
  max_tokens: 4096,
  reasoning_effort: 'medium',
  openai: {
    platform: 'openai',
    base_url: url,
    api_key_env_var: 'KODELET_SCRIPTED_KEY',
    api_mode: 'chat_completions',
  },
});
