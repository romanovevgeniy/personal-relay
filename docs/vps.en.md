# Choosing a VPS for Relay

[English README](../README.md) · [Русский](vps.md)

For one Desktop installation, start with **Ubuntu Server 24.04 LTS, 2 vCPUs, 4 GB RAM, 30 GB SSD and a static public IPv4 address**. These are sizing recommendations. The minimum for building the container has not been benchmarked. Claude runs remotely, so the VPS needs no GPU.

Any provider meeting the requirements is fine. Compare the total monthly price including IPv4, storage, outgoing traffic, backups and taxes. Check the cancellation terms before ordering.

## Before you connect

- Choose an amd64 or arm64 VM that permits Docker. Use a fresh Ubuntu 24.04 installation with SSH and root or sudo access.
- Desktop connects over SSH. No domain or public proxy port is needed. Keep ports 28080 and 28081 on loopback. Allow outbound DNS, HTTP and HTTPS for packages, images and API access.
- Check [Anthropic’s supported regions](https://www.anthropic.com/legal/supported-regions) for your situation. The server location alone cannot guarantee access.
- Obtain the SSH fingerprint from your provider’s console. Compare it with the wizard before confirming. Never share passwords, private keys or tokens in issues.

[Continue with Desktop setup](../README.md#desktop-wizard) · [Manual server setup](../README.md#server-only)
