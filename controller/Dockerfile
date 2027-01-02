FROM python:3.12-slim
RUN apt-get update && apt-get install -y --no-install-recommends libgomp1 && rm -rf /var/lib/apt/lists/* \
 && pip install --no-cache-dir lightgbm==4.6.0 numpy==2.2.6
WORKDIR /app
COPY . controller/
CMD ["python", "controller/serve.py"]
