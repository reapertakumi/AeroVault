package app.aerovault;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.net.Uri;
import android.net.http.SslError;
import android.os.Bundle;
import android.provider.MediaStore;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.SslErrorHandler;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.Toast;

import androidx.core.content.FileProvider;

import java.io.File;
import java.security.cert.X509Certificate;

/** AeroVault's web app in a web view, plus what only an app can do. */
public class MainActivity extends Activity {
    private static final int PICK_FILES = 1;
    private static final int TAKE_PHOTO = 2;

    private WebView web;
    private LinearLayout offline;
    private TextView offlineText;
    private ValueCallback<Uri[]> fileCallback;
    private String loaded = "";
    private View full; // a video playing full screen
    private WebChromeClient.CustomViewCallback fullDone;
    private FrameLayout root;
    private File photo; // being taken with the camera, for an upload

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        if (Prefs.server(this).isEmpty()) {
            startActivity(new Intent(this, SetupActivity.class));
            finish();
            return;
        }
        Notify.channels(this);
        buildViews();
        if (b != null) web.restoreState(b);
        if (web.getUrl() == null) load();
        BackupScheduler.apply(this);
        OfflineWorker.schedule(this);
        Updates.check(this, false);
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        if (web != null && !Prefs.server(this).equals(loaded)) load(); // server changed
    }

    private void load() {
        loaded = Prefs.server(this);
        offline.setVisibility(View.GONE);
        web.loadUrl(loaded + "/");
    }

    @SuppressLint({"SetJavaScriptEnabled", "AddJavascriptInterface"})
    private void buildViews() {
        root = new FrameLayout(this);
        root.setBackgroundColor(getColor(R.color.bg));
        if (BuildConfig.DEBUG) WebView.setWebContentsDebuggingEnabled(true); // phone-test.yml looks inside
        web = new WebView(this);
        web.setDefaultFocusHighlightEnabled(false); // no square around what was tapped
        web.setBackgroundColor(getColor(R.color.bg));
        root.addView(web, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));

        offline = new LinearLayout(this);
        offline.setOrientation(LinearLayout.VERTICAL);
        offline.setGravity(Gravity.CENTER);
        offline.setPadding(64, 64, 64, 64);
        offline.setBackgroundColor(getColor(R.color.bg));
        offlineText = new TextView(this);
        offlineText.setTextColor(getColor(R.color.text));
        offlineText.setTextSize(16);
        offlineText.setGravity(Gravity.CENTER);
        Button retry = new Button(this);
        retry.setText("Try again");
        retry.setOnClickListener(v -> load());
        Button change = new Button(this);
        change.setText("Change server");
        change.setOnClickListener(v -> startActivity(new Intent(this, SetupActivity.class)));
        Button kept = new Button(this);
        kept.setText("Files on this phone");
        kept.setOnClickListener(v -> startActivity(new Intent(this, OfflineActivity.class)));
        for (Button x : new Button[]{retry, kept, change}) {
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            lp.topMargin = (int) (12 * getResources().getDisplayMetrics().density);
            x.setLayoutParams(lp);
        }
        offline.addView(offlineText);
        offline.addView(retry);
        offline.addView(kept);
        offline.addView(change);
        offline.setVisibility(View.GONE);
        root.addView(offline, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        setContentView(root);

        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setMediaPlaybackRequiresUserGesture(false);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setUserAgentString(s.getUserAgentString() + Net.UA_TAG);
        CookieManager.getInstance().setAcceptCookie(true);
        CookieManager.getInstance().setAcceptThirdPartyCookies(web, false);
        web.addJavascriptInterface(new Bridge(), "AeroVaultApp");

        web.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest req) {
                Uri u = req.getUrl();
                Uri home = Uri.parse(Prefs.server(MainActivity.this));
                if (sameOrigin(u, home)) return false;
                try {
                    startActivity(new Intent(Intent.ACTION_VIEW, u)); // other sites open in the browser
                } catch (ActivityNotFoundException ignored) {
                }
                return true;
            }

            @Override
            public void onReceivedSslError(WebView view, SslErrorHandler handler, SslError error) {
                X509Certificate cert = error.getCertificate() == null ? null : error.getCertificate().getX509Certificate();
                if (cert != null && Net.pinned(MainActivity.this, cert)) handler.proceed();
                else {
                    handler.cancel();
                    showOffline("The server's certificate is not the one you trusted. If you renewed it on the Pi, choose Change server and trust it again.");
                }
            }

            @Override
            public void onReceivedError(WebView view, WebResourceRequest req, WebResourceError err) {
                if (req.isForMainFrame()) {
                    showOffline("Can't reach AeroVault at " + Prefs.server(MainActivity.this)
                            + ".\n\nAre you on your home Wi-Fi (or is Tailscale on)? Is the Pi running?\n\nPhoto backup keeps waiting and uploads as soon as it can.");
                }
            }

            @Override
            public boolean onRenderProcessGone(WebView view, RenderProcessGoneDetail detail) {
                // Android took the page's memory for another app: start it again
                root.removeView(web);
                web.destroy();
                web = null;
                recreate();
                return true;
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                CookieManager.getInstance().flush();
                String path = Uri.parse(url).getPath();
                if (path != null && !path.startsWith("/login")) ShareWorker.resume(getApplicationContext());
            }
        });

        web.setWebChromeClient(new WebChromeClient() {
            @Override
            public void onShowCustomView(View v, CustomViewCallback cb) {
                if (full != null) {
                    cb.onCustomViewHidden();
                    return;
                }
                full = v;
                fullDone = cb;
                v.setBackgroundColor(0xFF000000);
                root.addView(v, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
                bars(false);
            }

            @Override
            public void onHideCustomView() {
                if (full == null) return;
                root.removeView(full);
                full = null;
                fullDone = null;
                bars(true);
            }

            @Override
            public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> cb, FileChooserParams params) {
                if (fileCallback != null) fileCallback.onReceiveValue(null);
                fileCallback = cb;
                if (params.isCaptureEnabled() && takePhoto()) return true;
                Intent i = params.createIntent();
                if (params.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE) i.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                try {
                    startActivityForResult(i, PICK_FILES);
                    return true;
                } catch (ActivityNotFoundException e) {
                    fileCallback = null;
                    return false;
                }
            }
        });

        web.setDownloadListener((url, userAgent, disposition, mime, length) -> {
            if (url.startsWith("blob:") || url.startsWith("data:")) {
                Toast.makeText(this, "Use Copy for this one: the app cannot save it as a file.", Toast.LENGTH_LONG).show();
                return;
            }
            DownloadWorker.start(getApplicationContext(), url, disposition, mime);
            Toast.makeText(this, "Downloading…", Toast.LENGTH_SHORT).show();
        });
    }

    /** Opens the camera app; the picture goes to the page like a picked file. */
    private boolean takePhoto() {
        File dir = new File(getCacheDir(), "camera");
        File[] old = dir.listFiles();
        if (old != null) {
            for (File f : old) { // uploaded long ago
                if (System.currentTimeMillis() - f.lastModified() > 24L * 3600 * 1000) f.delete();
            }
        }
        if (!dir.isDirectory() && !dir.mkdirs()) return false;
        photo = new File(dir, "Photo " + new java.text.SimpleDateFormat("yyyy-MM-dd HH.mm.ss", java.util.Locale.US).format(new java.util.Date()) + ".jpg");
        Uri out = FileProvider.getUriForFile(this, getPackageName() + ".files", photo);
        Intent i = new Intent(MediaStore.ACTION_IMAGE_CAPTURE)
                .putExtra(MediaStore.EXTRA_OUTPUT, out)
                .addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION | Intent.FLAG_GRANT_READ_URI_PERMISSION);
        i.setClipData(android.content.ClipData.newRawUri("", out));
        try {
            startActivityForResult(i, TAKE_PHOTO);
            return true;
        } catch (ActivityNotFoundException | SecurityException e) {
            return false; // no camera app: pick a file instead
        }
    }

    static boolean sameOrigin(Uri a, Uri b) {
        return a.getHost() != null && a.getHost().equalsIgnoreCase(b.getHost()) && port(a) == port(b);
    }

    private static int port(Uri u) {
        if (u.getPort() > 0) return u.getPort();
        return "https".equals(u.getScheme()) ? 443 : 80;
    }

    private void showOffline(String msg) {
        offlineText.setText(msg);
        offline.setVisibility(View.VISIBLE);
    }

    @Override
    protected void onActivityResult(int req, int res, Intent data) {
        super.onActivityResult(req, res, data);
        if (req == PICK_FILES && fileCallback != null) {
            Uri[] picked = WebChromeClient.FileChooserParams.parseResult(res, data);
            if (picked == null && data != null && data.getClipData() != null) {
                int n = data.getClipData().getItemCount();
                picked = new Uri[n];
                for (int i = 0; i < n; i++) picked[i] = data.getClipData().getItemAt(i).getUri();
            }
            fileCallback.onReceiveValue(picked);
            fileCallback = null;
        }
        if (req == TAKE_PHOTO && fileCallback != null) {
            boolean ok = res == RESULT_OK && photo != null && photo.length() > 0;
            fileCallback.onReceiveValue(ok ? new Uri[]{FileProvider.getUriForFile(this, getPackageName() + ".files", photo)} : null);
            fileCallback = null;
        }
    }

    @Override
    protected void onSaveInstanceState(Bundle out) {
        super.onSaveInstanceState(out);
        if (web != null) web.saveState(out);
    }

    @Override
    @SuppressWarnings("deprecation")
    public void onBackPressed() {
        if (full != null) {
            WebChromeClient.CustomViewCallback cb = fullDone;
            root.removeView(full);
            full = null;
            fullDone = null;
            bars(true);
            cb.onCustomViewHidden();
            return;
        }
        if (web == null || offline.getVisibility() == View.VISIBLE) {
            super.onBackPressed();
            return;
        }
        // the page first closes what is open on top: a menu, a dialog, a photo
        web.evaluateJavascript("!!(window.avBack && window.avBack())", closed -> {
            if ("true".equals(closed) || web == null) return;
            if (web.canGoBack()) web.goBack();
            else moveTaskToBack(true); // stays ready: opening it again is instant
        });
    }

    @SuppressWarnings("deprecation")
    private void bars(boolean show) {
        getWindow().getDecorView().setSystemUiVisibility(show ? lightBars : View.SYSTEM_UI_FLAG_FULLSCREEN
                | View.SYSTEM_UI_FLAG_HIDE_NAVIGATION | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY);
        if (show) getWindow().clearFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        else getWindow().addFlags(android.view.WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
    }

    private int lightBars; // dark signs on the bars, for a light theme

    @Override
    protected void onPause() {
        super.onPause();
        CookieManager.getInstance().flush();
    }

    @Override
    protected void onDestroy() {
        if (web != null) web.destroy();
        super.onDestroy();
    }

    /** What the web app can ask of the phone app (window.AeroVaultApp). */
    private final class Bridge {
        @JavascriptInterface
        public void openBackup() {
            runOnUiThread(() -> startActivity(new Intent(MainActivity.this, BackupActivity.class)));
        }

        @JavascriptInterface
        public void changeServer() {
            runOnUiThread(() -> startActivity(new Intent(MainActivity.this, SetupActivity.class)));
        }

        /** Add → Take a photo works in this app. */
        @JavascriptInterface
        public boolean canCapture() {
            return true;
        }

        /** Paints the bars above and below the page in the colours of its theme. */
        @JavascriptInterface
        @SuppressWarnings("deprecation")
        public void setBars(String top, String bottom, boolean light) {
            final int t, b;
            try {
                t = android.graphics.Color.parseColor(top);
                b = android.graphics.Color.parseColor(bottom);
            } catch (RuntimeException e) {
                return;
            }
            runOnUiThread(() -> {
                getWindow().setStatusBarColor(t);
                getWindow().setNavigationBarColor(b);
                root.setBackgroundColor(t);
                lightBars = light ? View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR : 0;
                if (full == null) getWindow().getDecorView().setSystemUiVisibility(lightBars);
            });
        }

        @JavascriptInterface
        public String version() {
            return BuildConfig.VERSION_NAME;
        }

        /** Keeps a copy of a file on the phone (path on AeroVault). */
        @JavascriptInterface
        public void keepOffline(String path, String name) {
            if (path == null || !path.startsWith("/")) return;
            Offline.keep(getApplicationContext(), path, name == null || name.isEmpty() ? Offline.base(path) : name);
        }

        @JavascriptInterface
        public boolean isOffline(String path) {
            return path != null && Offline.has(getApplicationContext(), path);
        }

        @JavascriptInterface
        public void removeOffline(String path) {
            if (path == null) return;
            Offline.remove(getApplicationContext(), path);
            OfflineWorker.schedule(getApplicationContext());
        }

        @JavascriptInterface
        public void openOffline() {
            runOnUiThread(() -> startActivity(new Intent(MainActivity.this, OfflineActivity.class)));
        }

        @JavascriptInterface
        public void checkUpdate() {
            runOnUiThread(() -> Updates.check(MainActivity.this, true));
        }
    }

}
