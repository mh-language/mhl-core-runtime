# mhl-mail-smtp

The **official** SMTP `mail` extension for mhl. A workflow sends e-mail through an SMTP
server: a relay of your network, or a provider's submission endpoint (port 587 or 465).

It sends only. It reads no mailbox, and it does not speak a provider's HTTP API: for those,
call the API with `http.post`.

## Use

```sh
mhl extension install mhl.mail.smtp   # once per project (or use a bundle that ships it)
```

```mh
extension mail Notify from "mhl.mail.smtp" {
    host: "smtp.example.com"
    username: env("SMTP_USER")
    password: env("SMTP_PASSWORD")
    from: "Builds <builds@example.com>"
    allowed_recipients: ["*@example.com"]
}

workflow Nightly {
    step Report {
        var sent = Notify.send(
            to: ["team@example.com"],
            subject: "Nightly build",
            text: "All green.",
            attachments: ["out/report.csv"]
        )
        log("sent ${sent.message_id}")
    }
}
```

## Configuration

| Property | |
|---|---|
| `host` | Required. The server's name or address. Its certificate must be valid for this name. |
| `port` | Default 587 with `tls: "starttls"`, 465 with `"implicit"`, 25 with `"none"`. |
| `tls` | `"starttls"` (default): the connection is upgraded before anything else is sent, and the call fails when the server does not offer it. `"implicit"`: TLS from the first byte. `"none"`: no encryption. |
| `username`, `password` | The account to log in as: `AUTH PLAIN`, else `LOGIN`. Give both, or neither for a relay that takes no login. Use `env("SMTP_PASSWORD")`: the host resolves it and redacts it from every output. |
| `from` | The default sender: `"builds@example.com"` or `"Builds <builds@example.com>"`. |
| `allowed_recipients` | Required. Who a message may be addressed to. See below. |
| `timeout` | The limit of one `send` or `verify` as a whole. `30s` or `"30s"`. Default 30s. |
| `helo` | The name given to the server in `EHLO`. Default: the machine's host name. |

The process gets no environment variable but `SSL_CERT_FILE` and `SSL_CERT_DIR`, for a server
whose certificate a private authority signed. There is no option to skip certificate
verification.

## Who a declaration may write to

`allowed_recipients` is required, and every address of `to`, `cc` and `bcc` must match one of
its entries. A recipient that matches none fails the call before the package connects.

| Entry | Matches |
|---|---|
| `"ana@example.com"` | that address |
| `"*@example.com"` | any address at `example.com`, not at its subdomains |
| `"*@*.example.com"` | any address at a subdomain of `example.com` |
| `"*"` | any address |

The list is the declaration's, not the call's. When an agent composes the recipients or the
body, for example through a `tool` whose method calls `send`, the list is what limits where
the text it read can go. Keep it as narrow as the workflow needs, and prefer `"*"` only for a
workflow whose recipients a person supplies.

## Methods

### `send(to, subject, text, ...)`

| Argument | |
|---|---|
| `to` | Recipients shown in `To`. Each `"address"` or `"Name <address>"`. |
| `subject` | The subject line. A line break is an error. |
| `text` | The plain-text body. |
| `html` | By name. The HTML body. At least one of `text` and `html` is required. With both, the message carries the two as alternatives and the reader shows one. |
| `cc`, `bcc` | By name. More recipients. `bcc` ones are not named in the message. |
| `reply_to` | By name. Where a reply goes, when not to the sender. |
| `from` | By name. The sender of this message, instead of the declaration's. |
| `attachments` | By name. Paths of files to attach, relative to the directory `mhl` runs in. |
| `message_id` | By name. The `Message-ID`, instead of a random one. |

It returns `{message_id, recipients, response}`: the `Message-ID` header, every address the
server accepted the message for, and the server's reply to the message, which usually
carries its queue id.

- If the server refuses any recipient, the call fails and nothing is sent to the others.
- A message, attachments encoded, carries at most 25 MiB, and no more than the server's own
  limit when it states one.
- Addresses are plain ASCII `name@domain`. A quoted name part or an internationalized address
  is refused.
- A line break in a subject, an address or a `message_id` is an error, never part of the
  message's headers.

`send` is not idempotent. A step that is retried, or resumed after the message went out,
sends it again. Pass a `message_id` that is stable for the run and the step, such as
`"nightly-2026-12-28"`, so the receiving side can recognise the duplicate. `"nightly"`
becomes `<nightly@example.com>`, at the sender's domain.

An attachment path is read with the permissions of the `mhl` process. A workflow that lets
an agent choose the path lets it choose any file that process can read.

### `verify()`

Connects, upgrades to TLS and logs in as a `send` would, and sends nothing. It returns
`{ok, host, port, tls, auth, max_size}`: `tls` is the negotiated version or `"none"`, `auth`
the mechanism used or `"none"`, `max_size` the server's message limit in bytes or `null`.
Use it to check a declaration before the workflow depends on it.

## Encryption and the password

- With `"starttls"`, a server that does not offer STARTTLS fails the call. The package does
  not continue on the unencrypted connection.
- TLS 1.2 is the oldest version accepted.
- With `tls: "none"`, a declaration that has a password is refused unless `host` is this
  machine (`localhost` or a loopback address).

## Not in this version

- OAuth 2 (`XOAUTH2`). Gmail and Microsoft 365 accounts need an app password or an SMTP
  relay.
- Reading mail.
- Custom headers, inline images, and DKIM signing. The server that relays the message is
  what signs it.

## Develop

```sh
make build   # bin/mhl-mail-smtp
make test    # unit tests, against an SMTP server in the test process
make smoke   # through the runtime, against a fake server (python3); MHL=/path/to/mhl
```
