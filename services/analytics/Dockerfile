FROM python:3.12-slim

WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt && \
    adduser --disabled-password --gecos "" analytics && \
    mkdir -p /tmp/matplotlib && \
    chown -R analytics:analytics /app /tmp/matplotlib

COPY --chown=analytics:analytics app.py .

ENV MPLCONFIGDIR=/tmp/matplotlib \
    HOST=0.0.0.0 \
    PORT=8090
USER analytics
EXPOSE 8090
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 CMD ["python", "-c", "import os, urllib.request; port = os.environ.get('PORT', '8090'); urllib.request.urlopen(f'http://127.0.0.1:{port}/healthz', timeout=2).read()"]
CMD ["sh", "-c", "uvicorn app:app --host ${HOST:-0.0.0.0} --port ${PORT:-8090}"]
