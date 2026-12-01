import type { NextConfig } from "next";

// ブラウザからは同一オリジン(Next.js)の /api/* を呼び、Next.jsがGoバックエンドへ転送する。
// これにより viewer_session Cookie がファーストパーティのまま扱えるため、
// CORS設定やSameSite=Noneへの変更がGo側に不要になる。
//
// この転送を使うのは、ローカルとComposeである。AWS(Step 10のECS)では、同じパスをALBがGoへ直接送るため、
// Next.jsには届かない。転送するパスを変えるときは、infra/ecs/personal-calendar-ecs.yaml の
// BackendListenerRule もそろえる。
const backendOrigin = process.env.BACKEND_ORIGIN ?? "http://localhost:8080";

const nextConfig: NextConfig = {
  // Dockerイメージを作るときだけ、実行に必要なファイルを .next/standalone にまとめて出力する
  // (frontend/Dockerfile が NEXT_OUTPUT=standalone を渡す)。
  // Step 8のEC2のように next start で起動する場合は、これまでどおりの出力にする。
  output: process.env.NEXT_OUTPUT === "standalone" ? "standalone" : undefined,

  // Tailwind CSS v4をTurbopackで処理するための設定(create-next-appが生成したもの)
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },

  async rewrites() {
    return [
      // Goの合言葉ログインは /login にあるが、Next.js側の /login はログイン画面(SCR-001)が
      // 使うため、フロントからは /api/login として呼び分ける。
      { source: "/api/login", destination: `${backendOrigin}/login` },
      { source: "/api/logout", destination: `${backendOrigin}/logout` },
      { source: "/api/:path*", destination: `${backendOrigin}/api/:path*` },
      { source: "/auth/google/:path*", destination: `${backendOrigin}/auth/google/:path*` },
    ];
  },
};

export default nextConfig;
