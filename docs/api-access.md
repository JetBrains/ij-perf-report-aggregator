# Access to the IJ Perf API

The IJ Perf API at `https://ij-perf-api.labs.jb.gg` asks every caller for a credential. It is being closed in stages: `/api/mcp` first, the other endpoints later. An endpoint that is not closed yet still answers a call without a credential.

A refused call gets `401 Unauthorized`. Find your case below.

| You call the API from                                | What you need                                          |
| ---------------------------------------------------- | ------------------------------------------------------ |
| The dashboard in a browser                           | Nothing: the dashboard signs you in.                   |
| Claude Code, Codex or another MCP client             | Nothing: the client opens a sign-in in your browser.   |
| The `ij-perf` skill of the monorepo, on your machine | Run its `login` command once in 14 days.               |
| A tool that reads the sign-in of that skill          | The same `login`.                                      |
| A service, a script on a server, a CI build          | A token of a Space application that IJ Perf accepts.   |
| A tool that signs its users in to Space by itself    | Its Space application named in the IJ Perf deployment. |
| An Air Cloud session                                 | The `internal-ij-perf` connector of Air.               |

Every caller that IJ Perf accepts has the same access. A token needs no rights in Space: IJ Perf only asks Space whether the token is genuine.

## MCP clients

Register the server by its address and call a tool:

```sh
claude mcp add --transport http ijperf https://ij-perf-api.labs.jb.gg/api/mcp
```

On the first refused call the client reads from the `401` where to sign in, registers itself and opens the sign-in page of the dashboard in your browser. A client that returns to `localhost` is connected at once. The client then renews its token by itself for 14 days, after which you sign in again.

This needs a browser on the machine of the client. A client without one, such as an agent in a container, needs a token: see [Services, scripts and CI builds](#services-scripts-and-ci-builds).

## The ij-perf skill of the monorepo

```sh
./community/tools/bun.cmd ./.agents/skills/ij-perf/scripts/ij-perf.ts login
```

`login` opens a sign-in to Space in your browser and creates a Space permanent token in your name. The token has an empty scope: it says who you are and allows nothing in Space. It is valid for 14 days and is stored for your user only in `~/.config/ij-perf/credentials.json`. `logout` deletes it there and in Space.

These tools send the same stored token, so one `login` serves them all:

- the `ij-perf` skill;
- the Air app `ij-perf Graph`;
- the detector of the `pycharm-perf-triage` skill.

`IJ_PERF_TOKEN` in the environment wins over the stored token.

## Services, scripts and CI builds

A caller with no person at a browser sends the token of a Space application:

1. Take a Space application of your team, or create one for this. It needs no rights. It must be yours, so that you can replace its token.
2. Create a permanent token of the application and keep it where the caller keeps its secrets. Do not put it in a script or in a repository.
3. Send it with each call: `Authorization: Bearer <token>`.
4. Give the client id of the application to the IJ Perf maintainers. They add it to `auth.spaceApplications` of the IJ Perf deployment. The client id is not a secret.

```python
headers = {"Authorization": f"Bearer {os.environ['IJ_PERF_TOKEN']}"}
httpx.post("https://ij-perf-api.labs.jb.gg/api/mcp", json=payload, headers=headers)
```

A personal Space token does not work here. IJ Perf accepts the token of a person only if it was created through a sign-in application that the deployment names, and such a token ends after 14 days.

## Tools with a Space sign-in of their own

A tool that already signs its users in through its own Space application, and gives each of them a token with an empty scope, sends that token to IJ Perf as it is. Give the client id of the application to the IJ Perf maintainers. They add it to `auth.spaceSignIn.otherApplications` of the IJ Perf deployment.

Use this only for tokens with an empty scope. A token that carries the rights of its user in Space must not be sent to IJ Perf.

## Air Cloud sessions

A session in Air Cloud has no browser, so neither sign-in works there. Attach the `internal-ij-perf` connector to the Air project. Air then gives each session an address and a key for it, and the connector calls IJ Perf with a token of its own.

A session that calls `ij-perf-api.labs.jb.gg` directly, for example from an entry in `.mcp.json`, is refused. Replace the entry with the connector, or give the session an application token as described in [Services, scripts and CI builds](#services-scripts-and-ci-builds).

## When a call is refused

| What you see                                             | Why                                                                     |
| -------------------------------------------------------- | ----------------------------------------------------------------------- |
| `401` and the call had no `Authorization` header         | The endpoint is closed. Get a credential as described above.            |
| `401` with `error="invalid_token"` in `WWW-Authenticate` | IJ Perf did not accept the token that the call sent.                    |
| `503 Authentication is temporarily unavailable`          | IJ Perf could not reach Space or Google to check the token. Call again. |

IJ Perf does not accept a token when:

- it is the token of a Space application that the deployment does not name;
- it is the personal token of a Space user, not one that a `login` created;
- it has expired, or was deleted in Space;
- it is not a Space token at all.

The server log names the reason for each refused caller. The IJ Perf maintainers can read it for you.
