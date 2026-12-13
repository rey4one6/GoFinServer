FROM node:22-alpine
WORKDIR /app
COPY package.json ./
COPY dist ./dist
COPY static ./static
EXPOSE 8084
CMD ["node", "dist/server/server.js"]
