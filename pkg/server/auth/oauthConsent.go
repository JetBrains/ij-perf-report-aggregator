package auth

import (
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
)

type consentPage struct {
	ClientName   string
	Email        string
	RedirectHost string

	// the authorize request, which the form sends back
	Action        string
	ClientId      string
	RedirectURI   string
	State         string
	CodeChallenge string
	Method        string
}

const pageStyle = `
    :root { color-scheme: light dark; }
    body { font: 16px/1.5 system-ui, sans-serif; max-width: 34rem; margin: 12vh auto; padding: 0 16px; }
    h1 { font-size: 1.4rem; }
    dl { display: grid; grid-template-columns: max-content 1fr; gap: .4rem 1rem; margin: 1.5rem 0; }
    dt { opacity: .7; }
    dd { margin: 0; overflow-wrap: anywhere; font-weight: 600; }
    .actions { display: flex; gap: .75rem; }
    button { font: inherit; padding: .5rem 1.25rem; border-radius: 6px; border: 1px solid; cursor: pointer; background: transparent; color: inherit; }
    button.allow { background: #1f6feb; border-color: #1f6feb; color: #fff; }
    p.note { opacity: .7; font-size: .9rem; }`

var consentTemplate = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Connect to IJ Perf</title>
  <style>` + pageStyle + `</style>
</head>
<body>
  <h1>Connect an agent to IJ Perf</h1>
  <p>An MCP client asks to read IJ Perf data as you.</p>
  <dl>
    <dt>Client</dt><dd>{{.ClientName}}</dd>
    <dt>You</dt><dd>{{.Email}}</dd>
    <dt>Returns to</dt><dd>{{.RedirectHost}}</dd>
  </dl>
  <form method="post" action="{{.Action}}">
    <input type="hidden" name="response_type" value="code">
    <input type="hidden" name="client_id" value="{{.ClientId}}">
    <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
    <input type="hidden" name="state" value="{{.State}}">
    <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
    <input type="hidden" name="code_challenge_method" value="{{.Method}}">
    <div class="actions">
      <button class="allow" type="submit" name="decision" value="allow">Allow</button>
      <button type="submit" name="decision" value="deny">Cancel</button>
    </div>
  </form>
  <p class="note">Allow only if you started this from your own agent. The name of the client is its own claim;
  "Returns to" is the address it registered.</p>
</body>
</html>
`))

var errorTemplate = template.Must(template.New("error").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>IJ Perf sign-in</title>
  <style>` + pageStyle + `</style>
</head>
<body>
  <h1>The agent was not connected</h1>
  <p>{{.}}</p>
</body>
</html>
`))

func writePageHeaders(writer http.ResponseWriter, formAction string) {
	header := writer.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Frame-Options", "DENY")
	// not no-referrer: with it a browser sends "Origin: null" with the form, and the form is checked by its Origin
	header.Set("Referrer-Policy", "same-origin")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action "+formAction)
}

func writeConsentPage(writer http.ResponseWriter, page consentPage) {
	// a browser applies form-action to the redirect that answers the form too, so the address of the client has to
	// be allowed beside this page, or the redirect that Allow earns is dropped
	formAction := "'self'"
	if target, err := url.Parse(page.RedirectURI); err == nil {
		if target.Scheme == "http" || target.Scheme == "https" {
			formAction += " " + target.Scheme + "://" + target.Host
		} else {
			formAction += " " + target.Scheme + ":"
		}
	}
	writePageHeaders(writer, formAction)
	writer.WriteHeader(http.StatusOK)
	if err := consentTemplate.Execute(writer, page); err != nil {
		slog.Warn("MCP sign-in: cannot write the consent page", "error", err)
	}
}

func writeErrorPage(writer http.ResponseWriter, status int, message string) {
	writePageHeaders(writer, "'none'")
	writer.WriteHeader(status)
	if err := errorTemplate.Execute(writer, message); err != nil {
		slog.Warn("MCP sign-in: cannot write the error page", "error", err)
	}
}
