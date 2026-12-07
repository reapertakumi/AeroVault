package app.aerovault;

import android.content.Context;
import android.webkit.CookieManager;
import android.webkit.WebSettings;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.security.MessageDigest;
import java.security.cert.Certificate;
import java.security.cert.CertificateException;
import java.security.cert.X509Certificate;
import java.util.List;
import java.util.Map;

import javax.net.ssl.HostnameVerifier;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLPeerUnverifiedException;
import javax.net.ssl.SSLSession;
import javax.net.ssl.TrustManager;
import javax.net.ssl.TrustManagerFactory;
import javax.net.ssl.X509TrustManager;

/**
 * Requests to AeroVault from the app itself (backup, downloads). They use the
 * web view's sign-in cookie, and accept the server's self-signed certificate
 * only if it is the one the user trusted (its fingerprint is pinned).
 */
final class Net {
    private Net() {}

    static final String UA_TAG = " AeroVault-Android/" + BuildConfig.VERSION_NAME;

    private static String ua;

    static synchronized String userAgent(Context c) {
        if (ua == null) {
            String base;
            try {
                base = WebSettings.getDefaultUserAgent(c);
            } catch (RuntimeException e) {
                base = "Mozilla/5.0 (Linux; Android " + android.os.Build.VERSION.RELEASE + "; " + android.os.Build.MODEL + ")";
            }
            ua = base + UA_TAG;
        }
        return ua;
    }

    /** SHA-256 fingerprint as AB:CD:... */
    static String fingerprint(byte[] der) {
        try {
            byte[] h = MessageDigest.getInstance("SHA-256").digest(der);
            StringBuilder sb = new StringBuilder();
            for (int i = 0; i < h.length; i++) {
                if (i > 0) sb.append(':');
                sb.append(String.format("%02X", h[i]));
            }
            return sb.toString();
        } catch (Exception e) {
            throw new RuntimeException(e);
        }
    }

    static boolean pinned(Context c, Certificate cert) {
        String pin = Prefs.pin(c);
        if (pin.isEmpty() || cert == null) return false;
        try {
            return pin.equals(fingerprint(cert.getEncoded()));
        } catch (Exception e) {
            return false;
        }
    }

    private static X509TrustManager system() throws Exception {
        TrustManagerFactory f = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
        f.init((KeyStore) null);
        for (TrustManager t : f.getTrustManagers()) {
            if (t instanceof X509TrustManager) return (X509TrustManager) t;
        }
        throw new IllegalStateException("no trust manager");
    }

    /** Trusts what Android trusts, plus the pinned certificate. */
    private static final class PinTrust implements X509TrustManager {
        final X509TrustManager sys;
        final Context c;

        PinTrust(Context c) throws Exception {
            this.c = c;
            this.sys = system();
        }

        @Override
        public void checkClientTrusted(X509Certificate[] chain, String authType) throws CertificateException {
            sys.checkClientTrusted(chain, authType);
        }

        @Override
        public void checkServerTrusted(X509Certificate[] chain, String authType) throws CertificateException {
            try {
                sys.checkServerTrusted(chain, authType);
            } catch (CertificateException e) {
                if (chain == null || chain.length == 0 || !pinned(c, chain[0])) throw e;
            }
        }

        @Override
        public X509Certificate[] getAcceptedIssuers() {
            return sys.getAcceptedIssuers();
        }
    }

    private static void secure(Context c, HttpURLConnection con) throws IOException {
        if (!(con instanceof HttpsURLConnection)) return;
        HttpsURLConnection s = (HttpsURLConnection) con;
        try {
            SSLContext ctx = SSLContext.getInstance("TLS");
            ctx.init(null, new TrustManager[]{new PinTrust(c)}, null);
            s.setSSLSocketFactory(ctx.getSocketFactory());
        } catch (Exception e) {
            throw new IOException(e);
        }
        final HostnameVerifier def = HttpsURLConnection.getDefaultHostnameVerifier();
        s.setHostnameVerifier((host, session) -> def.verify(host, session) || pinnedSession(c, session));
    }

    private static boolean pinnedSession(Context c, SSLSession session) {
        try {
            Certificate[] certs = session.getPeerCertificates();
            return certs.length > 0 && pinned(c, certs[0]);
        } catch (SSLPeerUnverifiedException e) {
            return false;
        }
    }

    static String enc(String s) {
        try {
            return URLEncoder.encode(s, "UTF-8").replace("+", "%20");
        } catch (Exception e) {
            throw new RuntimeException(e);
        }
    }

    /** Opens a request to the server (path starts with /), signed in. */
    static HttpURLConnection open(Context c, String method, String path) throws IOException {
        String server = Prefs.server(c);
        HttpURLConnection con = (HttpURLConnection) new URL(server + path).openConnection();
        secure(c, con);
        con.setRequestMethod(method);
        con.setConnectTimeout(15000);
        con.setReadTimeout(120000);
        con.setInstanceFollowRedirects(false);
        con.setRequestProperty("X-AV", "1");
        con.setRequestProperty("User-Agent", userAgent(c));
        String cookie = CookieManager.getInstance().getCookie(server);
        if (cookie != null) con.setRequestProperty("Cookie", cookie);
        return con;
    }

    /** Keeps a renewed sign-in cookie, so the web view has it too. */
    static void keepCookies(Context c, HttpURLConnection con) {
        Map<String, List<String>> h = con.getHeaderFields();
        if (h == null) return;
        List<String> set = h.get("Set-Cookie");
        if (set == null) return;
        CookieManager cm = CookieManager.getInstance();
        for (String v : set) cm.setCookie(Prefs.server(c), v);
        cm.flush();
    }

    static final class Resp {
        final int code;
        final String body;

        Resp(int code, String body) {
            this.code = code;
            this.body = body;
        }

        boolean ok() { return code >= 200 && code < 300; }
    }

    static String read(InputStream in) throws IOException {
        if (in == null) return "";
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[16384];
        int n;
        while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
        in.close();
        return out.toString("UTF-8");
    }

    /** A request with an optional body (JSON or bytes). */
    static Resp call(Context c, String method, String path, byte[] body, String type) throws IOException {
        HttpURLConnection con = open(c, method, path);
        try {
            if (body != null) {
                con.setDoOutput(true);
                con.setRequestProperty("Content-Type", type);
                con.setFixedLengthStreamingMode(body.length);
                try (OutputStream o = con.getOutputStream()) {
                    o.write(body);
                }
            }
            int code = con.getResponseCode();
            keepCookies(c, con);
            String text = read(code >= 400 ? con.getErrorStream() : con.getInputStream());
            return new Resp(code, text);
        } finally {
            con.disconnect();
        }
    }

    static Resp json(Context c, String method, String path, String json) throws IOException {
        return call(c, method, path, json == null ? null : json.getBytes(StandardCharsets.UTF_8), "application/json");
    }

    /**
     * Connects once without checking the certificate, only to read it, so the
     * user can decide whether to trust it. Nothing is sent.
     */
    static String serverFingerprint(String server) throws IOException {
        HttpsURLConnection con = (HttpsURLConnection) new URL(server + "/healthz").openConnection();
        try {
            SSLContext ctx = SSLContext.getInstance("TLS");
            ctx.init(null, new TrustManager[]{new X509TrustManager() {
                @Override public void checkClientTrusted(X509Certificate[] chain, String authType) {}
                @Override public void checkServerTrusted(X509Certificate[] chain, String authType) {}
                @Override public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
            }}, null);
            con.setSSLSocketFactory(ctx.getSocketFactory());
            con.setHostnameVerifier((h, s) -> true);
            con.setConnectTimeout(15000);
            con.connect();
            Certificate[] certs = con.getServerCertificates();
            return fingerprint(certs[0].getEncoded());
        } catch (IOException e) {
            throw e;
        } catch (Exception e) {
            throw new IOException(e);
        } finally {
            con.disconnect();
        }
    }

    /** Checks an address answers like AeroVault: GET /api/status. */
    static Resp status(Context c, String server) throws IOException {
        HttpURLConnection con = (HttpURLConnection) new URL(server + "/api/status").openConnection();
        secure(c, con);
        con.setConnectTimeout(10000);
        con.setReadTimeout(15000);
        con.setRequestProperty("User-Agent", userAgent(c));
        try {
            int code = con.getResponseCode();
            return new Resp(code, read(code >= 400 ? con.getErrorStream() : con.getInputStream()));
        } finally {
            con.disconnect();
        }
    }
}
