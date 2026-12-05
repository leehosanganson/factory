FROM node:24-alpine
WORKDIR /app
COPY server.mjs index.html ./
USER node
EXPOSE 3000
ENV HOST=0.0.0.0
CMD ["node","server.mjs"]
