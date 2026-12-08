package app.aerovault;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.database.Cursor;
import android.net.Uri;
import android.os.Bundle;
import android.provider.OpenableColumns;
import android.text.InputType;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.Toast;

import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;

/**
 * "Share → AeroVault" from any app: asks which folder, copies the files
 * (the sharing app's permission ends with this screen) and hands them to
 * ShareWorker, which uploads them when AeroVault can be reached.
 */
public class ShareActivity extends Activity {
    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        if (Prefs.server(this).isEmpty()) {
            Toast.makeText(this, "Open AeroVault and connect to your server first.", Toast.LENGTH_LONG).show();
            startActivity(new Intent(this, SetupActivity.class));
            finish();
            return;
        }
        List<Uri> uris = uris(getIntent());
        String text = uris.isEmpty() ? getIntent().getStringExtra(Intent.EXTRA_TEXT) : null;
        if (uris.isEmpty() && (text == null || text.isEmpty())) {
            Toast.makeText(this, "Nothing to upload.", Toast.LENGTH_SHORT).show();
            finish();
            return;
        }
        int n = uris.isEmpty() ? 1 : uris.size();

        EditText folder = new EditText(this);
        folder.setSingleLine();
        folder.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        folder.setText(Prefs.get(this).getString("shareFolder", "/From phone"));
        folder.setSelectAllOnFocus(true);
        FrameLayout box = new FrameLayout(this);
        int pad = (int) (20 * getResources().getDisplayMetrics().density);
        box.setPadding(pad, pad / 2, pad, 0);
        box.addView(folder);

        new AlertDialog.Builder(this, android.R.style.Theme_DeviceDefault_Dialog_Alert)
                .setTitle(n == 1 ? "Upload to AeroVault" : "Upload " + n + " files to AeroVault")
                .setMessage("Into this folder:")
                .setView(box)
                .setPositiveButton("Upload", (d, w) -> start(uris, text, folder.getText().toString()))
                .setNegativeButton("Cancel", (d, w) -> finish())
                .setOnCancelListener(d -> finish())
                .show();
    }

    @SuppressWarnings("deprecation")
    private static List<Uri> uris(Intent i) {
        List<Uri> out = new ArrayList<>();
        if (Intent.ACTION_SEND_MULTIPLE.equals(i.getAction())) {
            ArrayList<Uri> l = i.getParcelableArrayListExtra(Intent.EXTRA_STREAM);
            if (l != null) for (Uri u : l) if (u != null) out.add(u);
        } else {
            Uri u = i.getParcelableExtra(Intent.EXTRA_STREAM);
            if (u != null) out.add(u);
        }
        if (out.isEmpty() && i.getClipData() != null) {
            for (int k = 0; k < i.getClipData().getItemCount(); k++) {
                Uri u = i.getClipData().getItemAt(k).getUri();
                if (u != null) out.add(u);
            }
        }
        return out;
    }

    private void start(List<Uri> uris, String text, String folder) {
        String to = folder.trim().replaceAll("/+$", "");
        if (!to.startsWith("/")) to = "/" + to;
        Prefs.get(this).edit().putString("shareFolder", to).apply();
        Toast.makeText(this, "Uploading to AeroVault…", Toast.LENGTH_SHORT).show();
        File dir = new File(getCacheDir(), "share/" + System.currentTimeMillis());
        final String target = to;
        // copy while the permission to read still holds; this screen stays until it is done
        new Thread(() -> {
            int copied = copy(uris, text, dir);
            runOnUiThread(() -> {
                if (copied > 0) ShareWorker.enqueue(getApplicationContext(), dir, target);
                else Toast.makeText(this, "Could not read what was shared.", Toast.LENGTH_LONG).show();
                finish();
            });
        }).start();
    }

    private int copy(List<Uri> uris, String text, File dir) {
        if (!dir.mkdirs()) return 0;
        Set<String> used = new HashSet<>();
        int n = 0;
        if (text != null) {
            String name = "Shared text " + new SimpleDateFormat("yyyy-MM-dd HH.mm", Locale.ROOT).format(new Date()) + ".txt";
            try (OutputStream out = new FileOutputStream(new File(dir, name))) {
                out.write(text.getBytes(java.nio.charset.StandardCharsets.UTF_8));
                n++;
            } catch (Exception ignored) {
            }
            return n;
        }
        for (Uri u : uris) {
            String name = unique(used, Uploader.safeName(name(u)));
            try (InputStream in = getContentResolver().openInputStream(u);
                 OutputStream out = new FileOutputStream(new File(dir, name))) {
                if (in == null) continue;
                byte[] buf = new byte[256 * 1024];
                int r;
                while ((r = in.read(buf)) > 0) out.write(buf, 0, r);
                n++;
            } catch (Exception e) {
                new File(dir, name).delete();
            }
        }
        return n;
    }

    private String name(Uri u) {
        try (Cursor c = getContentResolver().query(u, new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (c != null && c.moveToFirst() && !c.isNull(0)) {
                String s = c.getString(0);
                if (s != null && !s.isEmpty()) return s;
            }
        } catch (Exception ignored) {
        }
        String last = u.getLastPathSegment();
        return last != null && !last.isEmpty() ? last : "shared file";
    }

    private static String unique(Set<String> used, String name) {
        String n = name;
        int dot = name.lastIndexOf('.');
        String base = dot > 0 ? name.substring(0, dot) : name, ext = dot > 0 ? name.substring(dot) : "";
        for (int i = 2; !used.add(n.toLowerCase()); i++) n = base + " (" + i + ")" + ext;
        return n;
    }
}
