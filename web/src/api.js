// Thin client for the Floorproof HTTP API (server/). Errors from the API are
// JSON objects shaped {"error": {"code", "message"}}.

export class ApiError extends Error {
  constructor(status, code, message) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
  }
}

async function request(method, url, body) {
  let response;
  try {
    response = await fetch(url, {
      method,
      headers: body === undefined ? { Accept: 'application/json' } : { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, 'network', 'Could not reach the Floorproof server. Check the connection and try again.');
  }
  const text = await response.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (!response.ok) {
    const error = data && typeof data === 'object' ? data.error : null;
    const fallback = response.status === 413 ? 'The request is too large.' : `The server answered ${response.status}.`;
    throw new ApiError(response.status, error?.code ?? `http_${response.status}`, error?.message ?? fallback);
  }
  return data;
}

const reviewPath = (id) => `/api/reviews/${encodeURIComponent(id)}`;

export const api = {
  createDemoReview: () => request('POST', '/api/reviews/demo'),
  createReview: (payload) => request('POST', '/api/reviews', payload),
  getReview: (id) => request('GET', reviewPath(id)),
  // Finding IDs contain ":" and arbitrary fixture characters, so encode them.
  putDecision: (id, findingId, decision) =>
    request('PUT', `${reviewPath(id)}/decisions/${encodeURIComponent(findingId)}`, decision),
  punchListCsvUrl: (id) => `${reviewPath(id)}/punchlist.csv`,
  punchListJsonUrl: (id) => `${reviewPath(id)}/punchlist.json`,
};
