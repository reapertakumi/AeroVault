package app.aerovault;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;
import android.view.View;
import android.view.inputmethod.EditorInfo;
import android.widget.Button;
import android.widget.EditText;
import android.widget.ProgressBar;
import android.widget.TextView;

import java.io.IOException;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

import javax.net.ssl.SSLException;

/** Asks for the server address, checks it is an AeroVault and saves it. */
public class SetupActivity extends Activity {
    private EditText server;
    private TextView error;
    private Button connect;
    private ProgressBar progress;
    private final ExecutorService bg = Executors.newSingleThreadExecutor();

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        if (getActionBar() != null) getActionBar().setDisplayHomeAsUpEnabled(!Prefs.server(this).isEmpty());
        setContentView(R.layout.activity_setup);
        server = findViewById(R.id.server);
        error = findViewById(R.id.error);
        connect = findViewById(R.id.connect);
        progress = findViewById(R.id.progress);
        server.setText(Prefs.server(this));
        connect.setOnClickListener(v -> start());
        server.setOnEditorActionListener((v, id, e) -> {
            if (id == EditorInfo.IME_ACTION_GO) {
                start();
                return true;
            }
            return false;
        });
    }

    @Override
    public boolean onOptionsItemSelected(android.view.MenuItem mi) {
        if (mi.getItemId() != android.R.id.home) return super.onOptionsItemSelected(mi);
        finish();
        return true;
    }

    @Override
    protected void onDestroy() {
        bg.shutdownNow();
        super.onDestroy();
    }

    /** "192.168.1.10:8080/login" -> "http://192.168.1.10:8080" */
    static String normalize(String in) {
        String s = in.trim();
        if (s.isEmpty()) return "";
        if (!s.contains("://")) s = "http://" + s;
        Uri u = Uri.parse(s);
        if (u.getHost() == null || u.getHost().isEmpty()) return "";
        String scheme = u.getScheme() == null ? "http" : u.getScheme().toLowerCase();
        if (!scheme.equals("http") && !scheme.equals("https")) return "";
        String out = scheme + "://" + u.getHost();
        if (u.getPort() > 0) out += ":" + u.getPort();
        return out;
    }

    private void busy(boolean on) {
        progress.setVisibility(on ? View.VISIBLE : View.GONE);
        connect.setEnabled(!on);
        if (on) error.setVisibility(View.GONE);
    }

    private void fail(String msg) {
        busy(false);
        error.setText(msg);
        error.setVisibility(View.VISIBLE);
    }

    private void start() {
        final String url = normalize(server.getText().toString());
        if (url.isEmpty()) {
            fail("That does not look like an address. Example: http://192.168.1.10:8080");
            return;
        }
        ((android.view.inputmethod.InputMethodManager) getSystemService(INPUT_METHOD_SERVICE))
                .hideSoftInputFromWindow(server.getWindowToken(), 0); // an answer would end up behind it
        busy(true);
        bg.execute(() -> check(url, 0));
    }

    private void check(String url, int hops) {
        try {
            Net.Resp r = Net.status(this, url);
            if ((r.code == 301 || r.code == 302 || r.code == 307 || r.code == 308) && hops < 3) {
                // e.g. http:// on the HTTPS port is sent on to https://
                HttpURLConnection con = (HttpURLConnection) new URL(url + "/api/status").openConnection();
                con.setInstanceFollowRedirects(false);
                String loc = con.getHeaderField("Location");
                con.disconnect();
                String next = loc == null ? "" : normalize(loc);
                if (!next.isEmpty() && !next.equals(url)) {
                    check(next, hops + 1);
                    return;
                }
            }
            if (r.code != 200 || !r.body.contains("setupNeeded")) {
                runOnUiThread(() -> fail("Something answers at " + url + ", but it is not AeroVault (HTTP " + r.code + ")."));
                return;
            }
            runOnUiThread(() -> done(url));
        } catch (SSLException e) {
            askTrust(url);
        } catch (IOException e) {
            runOnUiThread(() -> fail("Could not reach " + url + ".\n\nIs the phone on the same Wi-Fi as the Pi (or is Tailscale on)? Is the address and port right?\n\n(" + e.getMessage() + ")"));
        }
    }

    /** The server's certificate is its own (self-signed): ask before trusting it. */
    private void askTrust(String url) {
        String fp;
        try {
            fp = Net.serverFingerprint(url);
        } catch (IOException e) {
            runOnUiThread(() -> fail("Could not open a secure connection to " + url + ": " + e.getMessage()));
            return;
        }
        final String pin = fp;
        runOnUiThread(() -> new AlertDialog.Builder(this)
                .setTitle("Trust this server?")
                .setMessage("This AeroVault uses its own HTTPS certificate (normal for a Pi at home). Trust it only if " + url
                        + " is your AeroVault.\n\nCertificate fingerprint (SHA-256):\n" + pin
                        + "\n\nIf the certificate changes later, the app stops connecting until you trust the new one here.")
                .setPositiveButton("Trust", (d, w) -> {
                    Prefs.get(this).edit().putString("pin", pin).apply();
                    bg.execute(() -> check(url, 0));
                })
                .setNegativeButton("Cancel", (d, w) -> busy(false))
                .setOnCancelListener(d -> busy(false))
                .show());
    }

    private void done(String url) {
        String old = Prefs.server(this);
        long n = 0;
        if (!old.isEmpty() && !url.equals(old)) {
            try (DoneDb db = new DoneDb(this)) {
                n = db.count();
            }
        }
        if (n == 0) {
            finish(url);
            return;
        }
        // another AeroVault has none of the photos that were backed up
        new AlertDialog.Builder(this)
                .setTitle("Is this the same AeroVault?")
                .setMessage("This phone has backed up " + n + (n == 1 ? " photo or video" : " photos and videos") + " to " + old
                        + ". If this is a different AeroVault, they are uploaded to it too.")
                .setPositiveButton("Same, new address", (d, w) -> finish(url))
                .setNegativeButton("A different one", (d, w) -> {
                    try (DoneDb db = new DoneDb(this)) {
                        db.clear();
                    }
                    finish(url);
                })
                .setOnCancelListener(d -> busy(false))
                .show();
    }

    private void finish(String url) {
        boolean changed = !url.equals(Prefs.server(this));
        Prefs.get(this).edit().putString("server", url).apply();
        if (changed) {
            android.webkit.CookieManager.getInstance().removeAllCookies(null);
        }
        Intent i = new Intent(this, MainActivity.class);
        i.addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_NEW_TASK);
        startActivity(i);
        finish();
    }
}
