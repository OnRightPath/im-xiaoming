ARG BASE=local/claude-work:latest
FROM ${BASE}
COPY package*.json /opt/im-acp/
RUN cd /opt/im-acp && npm ci --ignore-scripts --omit=dev --omit=optional --fetch-timeout=30000 --fetch-retries=1 --no-audit --no-fund && npm cache clean --force
COPY im-runner /usr/local/bin/im-runner
ENV CLAUDE_CODE_EXECUTABLE=/usr/local/bin/claude PATH=/opt/im-acp/node_modules/.bin:$PATH HOME=/tmp/home DISABLE_AUTOUPDATER=1 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/im-runner"]
CMD ["claude-agent-acp"]
