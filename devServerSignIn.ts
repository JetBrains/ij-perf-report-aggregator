import { createHash, randomBytes } from "node:crypto"
import { mkdir, readFile, writeFile } from "node:fs/promises"
import type { IncomingMessage, ServerResponse } from "node:http"
import { homedir } from "node:os"
import path from "node:path"
import type { Connect, Plugin } from "vite"

const CALLBACK_PATH = "/__ij-perf-sign-in"
const STORE_FILE = path.join(homedir(), ".config", "ij-perf", "dashboard-dev-server.json")
const RENEW_BEFORE_MS = 60_000
const PENDING_SIGN_IN_MS = 10 * 60_000

interface Metadata {
  issuer: string
  authorization_endpoint: string
  token_endpoint: string
  registration_endpoint: string
}

interface SignIn {
  clientId: string
  accessToken?: string
  refreshToken?: string
  expiresAt?: number
}

interface PendingSignIn {
  verifier: string
  redirectUri: string
  returnTo: string
  startedAt: number
}

interface TokenAnswer {
  access_token: string
  refresh_token: string
  expires_in: number
}

/**
 * Signs the developer in to the IJ Perf API through its OAuth server, the way an MCP client does, and adds the token
 * to the `/api` requests that the dev server proxies to `apiUrl`. `IJ_PERF_TOKEN`, when set, is sent instead.
 * A backend without the OAuth server (a local one) is called without a credential.
 */
export function ijPerfSignIn(apiUrl: string): Plugin {
  const middleware = createMiddleware(apiUrl, process.env.IJ_PERF_TOKEN?.trim() ?? "")
  return {
    name: "ij-perf-sign-in",
    configureServer(server) {
      server.middlewares.use(middleware)
    },
    configurePreviewServer(server) {
      server.middlewares.use(middleware)
    },
  }
}

function createMiddleware(apiUrl: string, envToken: string): Connect.NextHandleFunction {
  const apiOrigin = new URL(apiUrl).origin
  const pending = new Map<string, PendingSignIn>()
  let metadata: Promise<Metadata | null> | null = null
  let renewal: Promise<string | null> | null = null

  function readMetadata(): Promise<Metadata | null> {
    metadata ??= fetch(`${apiOrigin}/.well-known/oauth-authorization-server`)
      .then(async (response) => (response.ok ? ((await response.json()) as Metadata) : null))
      .catch((error: unknown) => {
        metadata = null
        throw new Error(`Cannot reach ${apiOrigin}: ${describe(error)}`, { cause: error })
      })
    return metadata
  }

  async function accessToken(server: Metadata): Promise<string | null> {
    const store = await readStore()
    const signIn = store[apiOrigin]
    if (signIn?.accessToken != null && (signIn.expiresAt ?? 0) - Date.now() > RENEW_BEFORE_MS) {
      return signIn.accessToken
    }
    if (signIn?.refreshToken == null) {
      return null
    }
    renewal ??= renew(server, signIn).finally(() => {
      renewal = null
    })
    return renewal
  }

  async function renew(server: Metadata, signIn: SignIn): Promise<string | null> {
    const response = await postForm(server.token_endpoint, {
      grant_type: "refresh_token",
      refresh_token: signIn.refreshToken ?? "",
      client_id: signIn.clientId,
    })
    if (response.status === 400) {
      await writeStore(apiOrigin, { clientId: signIn.clientId })
      return null
    }
    return saveTokens(signIn.clientId, await readTokens(response))
  }

  async function saveTokens(clientId: string, answer: TokenAnswer): Promise<string> {
    await writeStore(apiOrigin, {
      clientId,
      accessToken: answer.access_token,
      refreshToken: answer.refresh_token,
      expiresAt: Date.now() + answer.expires_in * 1000,
    })
    return answer.access_token
  }

  async function clientId(server: Metadata, redirectUri: string): Promise<string> {
    const store = await readStore()
    const known = store[apiOrigin]?.clientId
    if (known != null) {
      return known
    }
    const response = await fetch(server.registration_endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ client_name: "IJ Perf dashboard dev server", redirect_uris: [redirectUri] }),
    })
    if (!response.ok) {
      throw new Error(`${server.registration_endpoint} answered ${response.status}: ${await response.text()}`)
    }
    const registered = (await response.json()) as { client_id: string }
    await writeStore(apiOrigin, { clientId: registered.client_id })
    return registered.client_id
  }

  async function startSignIn(server: Metadata, request: IncomingMessage, response: ServerResponse): Promise<void> {
    const now = Date.now()
    for (const [state, signIn] of pending) {
      if (now - signIn.startedAt > PENDING_SIGN_IN_MS) {
        pending.delete(state)
      }
    }

    const redirectUri = `http://localhost:${request.socket.localPort}${CALLBACK_PATH}`
    const verifier = randomBytes(32).toString("base64url")
    const state = randomBytes(16).toString("base64url")
    pending.set(state, { verifier, redirectUri, returnTo: request.url ?? "/", startedAt: now })

    const target = new URL(server.authorization_endpoint)
    target.search = new URLSearchParams({
      response_type: "code",
      client_id: await clientId(server, redirectUri),
      redirect_uri: redirectUri,
      state,
      code_challenge: createHash("sha256").update(verifier).digest("base64url"),
      code_challenge_method: "S256",
    }).toString()
    redirect(response, target.toString())
  }

  async function finishSignIn(server: Metadata, query: URLSearchParams, response: ServerResponse): Promise<void> {
    const state = query.get("state") ?? ""
    const signIn = pending.get(state)
    pending.delete(state)
    if (signIn == null) {
      answer(response, 400, "This sign-in was not started by this dev server, or it took too long. Open the dashboard again.")
      return
    }
    if (query.get("iss") !== server.issuer) {
      answer(response, 400, `The sign-in answer did not come from ${server.issuer}.`)
      return
    }
    const code = query.get("code")
    if (code == null) {
      answer(response, 401, `IJ Perf refused the sign-in: ${query.get("error_description") ?? query.get("error") ?? "no code"}`)
      return
    }

    const client = await clientId(server, signIn.redirectUri)
    const tokens = await postForm(server.token_endpoint, {
      grant_type: "authorization_code",
      code,
      client_id: client,
      redirect_uri: signIn.redirectUri,
      code_verifier: signIn.verifier,
    })
    await saveTokens(client, await readTokens(tokens))
    redirect(response, signIn.returnTo)
  }

  async function handle(request: IncomingMessage, response: ServerResponse, next: Connect.NextFunction): Promise<void> {
    const url = new URL(request.url ?? "/", "http://localhost")
    const isApi = url.pathname.startsWith("/api/")
    const isCallback = url.pathname === CALLBACK_PATH
    const isPage = request.method === "GET" && (request.headers.accept ?? "").includes("text/html")
    if (!isApi && !isCallback && !isPage) {
      next()
      return
    }

    if (isApi) {
      delete request.headers.cookie
    }
    if (envToken !== "") {
      if (isApi) {
        request.headers.authorization = `Bearer ${envToken}`
      }
      next()
      return
    }

    const server = await readMetadata()
    if (server == null) {
      next()
      return
    }
    if (isCallback) {
      await finishSignIn(server, url.searchParams, response)
      return
    }

    const token = await accessToken(server)
    if (token == null && isPage) {
      await startSignIn(server, request, response)
    } else if (token == null) {
      answer(response, 401, "The dev server is not signed in to IJ Perf. Reload the page to sign in.")
    } else {
      if (isApi) {
        request.headers.authorization = `Bearer ${token}`
      }
      next()
    }
  }

  return (request, response, next) => {
    handle(request, response, next).catch((error: unknown) => {
      answer(response, 502, `IJ Perf sign-in of the dev server failed: ${describe(error)}`)
    })
  }
}

async function readStore(): Promise<Record<string, SignIn>> {
  try {
    return JSON.parse(await readFile(STORE_FILE, "utf8")) as Record<string, SignIn>
  } catch {
    return {}
  }
}

async function writeStore(apiOrigin: string, signIn: SignIn): Promise<void> {
  const store = await readStore()
  store[apiOrigin] = signIn
  await mkdir(path.dirname(STORE_FILE), { recursive: true, mode: 0o700 })
  await writeFile(STORE_FILE, JSON.stringify(store, null, 2), { mode: 0o600 })
}

function postForm(url: string, form: Record<string, string>): Promise<Response> {
  return fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams(form).toString(),
  })
}

async function readTokens(response: Response): Promise<TokenAnswer> {
  if (!response.ok) {
    throw new Error(`${response.url} answered ${response.status}: ${await response.text()}`)
  }
  return (await response.json()) as TokenAnswer
}

function redirect(response: ServerResponse, location: string): void {
  response.writeHead(302, { Location: location, "Cache-Control": "no-store" })
  response.end()
}

function answer(response: ServerResponse, status: number, message: string): void {
  response.writeHead(status, { "Content-Type": "text/plain; charset=utf-8", "Cache-Control": "no-store" })
  response.end(message)
}

function describe(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}
