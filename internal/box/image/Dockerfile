# The sandbox in which an agent works. It has four users:
#   root   only starts things, and has no more rights than it needs for that
#   relay  (1003) passes network traffic on to the app
#   login  (1001) runs the agent, and is the only one that can read its sign-in
#   work   (1000) runs every command of the agent
FROM node:24-bookworm-slim
ARG CLAUDE=2.1.357 CODEX=0.180.0
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl gh git jq less make patch procps python3 python3-venv ripgrep unzip xz-utils \
 && rm -rf /var/lib/apt/lists/*
# The app finds this step in Docker's cache by its first word.
RUN : workmate-sandbox; npm install -g @anthropic-ai/claude-code@$CLAUDE @openai/codex@$CODEX && npm cache clean --force
COPY --from=golang:1.27-bookworm /usr/local/go /usr/local/go
RUN ln -s /usr/local/go/bin/go /usr/local/go/bin/gofmt /usr/local/bin/
RUN userdel -r node && install -d -m 755 /opt/box /opt/box/gh \
 && groupadd -g 1000 box && groupadd -g 1003 relay \
 && useradd -u 1000 -g 1000 -d /work/.home -s /bin/bash work \
 && useradd -u 1001 -g 1000 -d /login -s /opt/box/bin/bash login \
 && useradd -u 1003 -g 1003 -d /nonexistent -s /usr/sbin/nologin relay \
 && install -d -o work -g box -m 2775 /work && install -d -o login -g box -m 700 /login \
 && git config --system safe.directory '*' && git config --system core.sharedRepository group \
 && echo '[ "$(id -u)" != 1000 ] || echo 1000 > /proc/self/oom_score_adj' > /etc/profile.d/first.sh \
 && find / -xdev -perm /6000 -type f -exec chmod a-s {} +
COPY --chmod=755 enter run-as-work take-in give-back clean skills /opt/box/
COPY --chmod=644 relay.js mcp.json /opt/box/
COPY --chmod=644 gh.yml /opt/box/gh/config.yml
COPY --chmod=644 gh-hosts.yml /opt/box/gh/hosts.yml
COPY --chmod=755 as-work /opt/box/bin/bash
COPY --chmod=755 codex /opt/box/bin/codex
RUN cd /opt/box/bin && for p in sh zsh git codex-hands; do ln -s bash $p; done
USER 1003:1003
CMD ["node", "/opt/box/relay.js"]
