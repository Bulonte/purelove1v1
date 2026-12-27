import { defineConfig, loadEnv } from "vite";

export default defineConfig(({ mode }) => {
	const env = loadEnv(mode, "..", "EYES_");
	const target = `${env.EYES_TLS_CERT ? "https" : "http"}://${env.EYES_ADDR || "127.0.0.1:8787"}`;
	return {
		build: { rollupOptions: { input: ["index.html", "admin.html"] } },
		server: {
			host: "127.0.0.1",
			proxy: {
				"/api": {
					target,
					changeOrigin: true,
					configure(proxy) {
						proxy.on("proxyReq", (out, req) => {
							if (req.headers.origin === `http://${req.headers.host}`)
								out.setHeader("Origin", target);
						});
					},
				},
			},
		},
	};
});
