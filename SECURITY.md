# Security

Please do not open a public issue for a vulnerability. Use **Report a vulnerability** in the *Security* tab
of the GitHub repository: only the maintainers see it.

Only the latest version is maintained.

Worth knowing before you report, or before you deploy:

- The service speaks plain HTTP and is only published on the local machine. TLS and exposure to the Internet
  are up to the reverse proxy in front of it.
- A **server** token works from anywhere until it expires, by design. A **browser** token is tied to an
  origin, which stops other sites but not a script that forges the header; the quotas limit the damage.
- The addresses being typed are personal data. They are not written to the logs, but they are kept in Redis
  as cache keys, for 5 days by default.
