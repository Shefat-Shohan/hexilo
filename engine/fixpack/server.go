package fixpack

import (
	"fmt"
	"net/url"
	"strings"
)

// Server rules. Apache rules go in the site's .htaccess (or the virtual host);
// Nginx rules go in the site's server { } block, then `nginx -s reload`.

func redirectRules(pairs [][2]string) []Rule {
	if len(pairs) == 0 {
		return nil
	}
	var ap, ng strings.Builder
	ap.WriteString("# Permanent redirects (mod_alias)\n")
	for _, p := range pairs {
		from, to := p[0], p[1]
		if strings.Contains(from, "?") {
			// mod_alias ignores query strings: match it with mod_rewrite.
			pth, q, _ := strings.Cut(from, "?")
			fmt.Fprintf(&ap, "RewriteEngine On\nRewriteCond %%{QUERY_STRING} ^%s$\nRewriteRule ^%s$ %s? [R=301,L]\n",
				regexpQuote(q), regexpQuote(strings.TrimPrefix(pth, "/")), to)
			continue
		}
		fmt.Fprintf(&ap, "Redirect 301 %s %s\n", from, to)
	}
	for _, p := range pairs {
		from, to := p[0], p[1]
		if pth, q, ok := strings.Cut(from, "?"); ok {
			fmt.Fprintf(&ng, "location = %s {\n    if ($args = \"%s\") { return 301 %s; }\n}\n", pth, q, to)
			continue
		}
		fmt.Fprintf(&ng, "location = %s { return 301 %s; }\n", from, to)
	}
	return []Rule{
		{Server: "apache", Label: "Redirects (.htaccess)", Code: strings.TrimRight(ap.String(), "\n")},
		{Server: "nginx", Label: "Redirects (server block)", Code: strings.TrimRight(ng.String(), "\n")},
	}
}

func regexpQuote(s string) string {
	return strings.NewReplacer(`.`, `\.`, `+`, `\+`, `*`, `\*`, `?`, `\?`, `(`, `\(`, `)`, `\)`, `[`, `\[`, `]`, `\]`,
		`^`, `\^`, `$`, `\$`, `|`, `\|`).Replace(s)
}

var httpsRules = []Rule{
	{Server: "apache", Label: "Send every visitor to HTTPS (.htaccess)", Code: `RewriteEngine On
RewriteCond %{HTTPS} off
RewriteRule ^ https://%{HTTP_HOST}%{REQUEST_URI} [L,R=301]

# Once HTTPS works everywhere: tell browsers to always use it.
<IfModule mod_headers.c>
  Header always set Strict-Transport-Security "max-age=31536000"
</IfModule>`},
	{Server: "nginx", Label: "Send every visitor to HTTPS", Code: `server {
    listen 80;
    server_name example.com www.example.com;  # your domain names
    return 301 https://$host$request_uri;
}

# In the HTTPS server block, once HTTPS works everywhere:
add_header Strict-Transport-Security "max-age=31536000" always;`},
}

var compressionRules = []Rule{
	{Server: "apache", Label: "Compress text files (.htaccess)", Code: `<IfModule mod_deflate.c>
  AddOutputFilterByType DEFLATE text/html text/plain text/css text/xml application/xml
  AddOutputFilterByType DEFLATE application/javascript text/javascript application/json image/svg+xml
</IfModule>`},
	{Server: "nginx", Label: "Compress text files (http or server block)", Code: `gzip on;
gzip_comp_level 5;
gzip_min_length 1024;
gzip_types text/plain text/css text/xml application/xml application/javascript text/javascript application/json image/svg+xml;`},
}

var cachingRules = []Rule{
	{Server: "apache", Label: "Let browsers keep images, styles and scripts (.htaccess)", Code: `<IfModule mod_expires.c>
  ExpiresActive On
  ExpiresByType image/jpeg "access plus 1 year"
  ExpiresByType image/png "access plus 1 year"
  ExpiresByType image/webp "access plus 1 year"
  ExpiresByType image/avif "access plus 1 year"
  ExpiresByType image/svg+xml "access plus 1 year"
  ExpiresByType font/woff2 "access plus 1 year"
  ExpiresByType text/css "access plus 1 month"
  ExpiresByType application/javascript "access plus 1 month"
  ExpiresByType text/javascript "access plus 1 month"
</IfModule>`},
	{Server: "nginx", Label: "Let browsers keep images, styles and scripts (server block)", Code: `location ~* \.(jpe?g|png|gif|webp|avif|svg|ico|woff2?)$ {
    expires 1y;
    add_header Cache-Control "public";
}
location ~* \.(css|js)$ {
    expires 30d;
    add_header Cache-Control "public";
}`},
}

var tlsRules = []Rule{
	{Server: "apache", Label: "Allow only TLS 1.2 and 1.3 (virtual host, mod_ssl)", Code: `SSLProtocol -all +TLSv1.2 +TLSv1.3`},
	{Server: "nginx", Label: "Allow only TLS 1.2 and 1.3 (server block)", Code: `ssl_protocols TLSv1.2 TLSv1.3;`},
}

var unsetRobotsHeader = []Rule{
	{Server: "apache", Label: "Stop sending the noindex header (.htaccess)", Code: `# Remove the line that sets it (Header set X-Robots-Tag "noindex"), or:
<IfModule mod_headers.c>
  Header unset X-Robots-Tag
</IfModule>`},
	{Server: "nginx", Label: "Stop sending the noindex header", Code: `# Delete this line from the server or location block that serves the page:
#     add_header X-Robots-Tag "noindex";
# then reload: nginx -s reload`},
}

// ---------- messages to the host ----------

func (b *builder) hostMessage(subject, problem string, ask ...string) {
	host := b.in.URL
	if u, err := url.Parse(b.in.URL); err == nil && u.Host != "" {
		host = u.Hostname()
	}
	var body strings.Builder
	fmt.Fprintf(&body, "Hello,\n\nI run %s, which you host. %s\n", host, problem)
	if len(b.in.Evidence) > 0 {
		body.WriteString("\nWhat we measured:\n")
		for i, e := range b.in.Evidence {
			if i == 6 {
				break
			}
			fmt.Fprintf(&body, "- %s\n", e)
		}
	}
	if len(ask) > 0 {
		body.WriteString("\nCould you please:\n")
		for _, a := range ask {
			fmt.Fprintf(&body, "- %s\n", a)
		}
	}
	body.WriteString("\nPlease let me know when it is done, or if you need anything from me.\n\nThank you,\n[your name]")
	b.p.HostMessage = &Message{Subject: subject + " (" + host + ")", Body: body.String()}
}
