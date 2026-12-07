package app.aerovault;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.View;
import android.widget.Button;
import android.widget.CompoundButton;
import android.widget.EditText;
import android.widget.Switch;
import android.widget.TextView;

import java.util.ArrayList;
import java.util.List;

/** Settings and status of the photo backup. */
public class BackupActivity extends Activity implements SharedPreferences.OnSharedPreferenceChangeListener {
    private static final int ASK = 7;

    private Switch enabled;
    private TextView status;
    private Button permission;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        setContentView(R.layout.activity_backup);
        enabled = findViewById(R.id.enabled);
        status = findViewById(R.id.status);
        permission = findViewById(R.id.permission);
        SharedPreferences p = Prefs.get(this);

        enabled.setChecked(Prefs.backupOn(this));
        enabled.setOnCheckedChangeListener((v, on) -> {
            if (on) turnOn();
            else {
                p.edit().putBoolean("backup", false).apply();
                BackupScheduler.apply(this);
                Prefs.status(this, "Off");
            }
        });

        bindSwitch(R.id.videos, "videos", Prefs.videos(this));
        bindSwitch(R.id.camera, "camera", Prefs.cameraOnly(this));
        bindSwitch(R.id.wifi, "wifi", Prefs.wifiOnly(this));
        bindSwitch(R.id.charging, "charging", Prefs.charging(this));

        EditText folder = findViewById(R.id.folder);
        folder.setText(Prefs.folder(this));
        folder.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int a, int b, int c) {}
            @Override public void onTextChanged(CharSequence s, int a, int b, int c) {}
            @Override
            public void afterTextChanged(Editable e) {
                String f = e.toString().trim();
                if (f.isEmpty()) f = "/Camera";
                if (!f.startsWith("/")) f = "/" + f;
                p.edit().putString("folder", f).apply();
            }
        });

        findViewById(R.id.now).setOnClickListener(v -> {
            if (!Prefs.backupOn(this)) {
                enabled.setChecked(true);
                return;
            }
            Prefs.status(this, "Starting…");
            BackupScheduler.now(this);
        });
        permission.setOnClickListener(v -> startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                Uri.fromParts("package", getPackageName(), null))));
        ((TextView) findViewById(R.id.server)).setText("Connected to " + Prefs.server(this)
                + "\n" + new DoneDb(this).count() + " photos and videos backed up from this phone · app " + BuildConfig.VERSION_NAME);
        findViewById(R.id.change).setOnClickListener(v -> startActivity(new Intent(this, SetupActivity.class)));
    }

    private void bindSwitch(int id, String key, boolean value) {
        Switch s = findViewById(id);
        s.setChecked(value);
        s.setOnCheckedChangeListener((CompoundButton v, boolean on) -> {
            Prefs.get(this).edit().putBoolean(key, on).apply();
            BackupScheduler.apply(this); // network and charging rules changed
        });
    }

    @Override
    protected void onResume() {
        super.onResume();
        Prefs.get(this).registerOnSharedPreferenceChangeListener(this);
        refresh();
    }

    @Override
    protected void onPause() {
        Prefs.get(this).unregisterOnSharedPreferenceChangeListener(this);
        super.onPause();
    }

    @Override
    public void onSharedPreferenceChanged(SharedPreferences p, String key) {
        if ("status".equals(key)) runOnUiThread(this::refresh);
    }

    private void refresh() {
        boolean all = BackupWorker.canRead(this);
        boolean some = Build.VERSION.SDK_INT >= 34
                && checkSelfPermission(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED) == PackageManager.PERMISSION_GRANTED;
        permission.setVisibility(Prefs.backupOn(this) && !all ? View.VISIBLE : View.GONE);
        String s = Prefs.status(this);
        if (Prefs.backupOn(this) && !all) {
            s = some ? "You allowed only some photos. To back up all of them, allow access to all photos."
                    : "AeroVault may not read your photos yet.";
        }
        status.setText(s.isEmpty() ? (Prefs.backupOn(this) ? "Waiting for the first run…" : "Off") : s);
    }

    private String[] wanted() {
        List<String> p = new ArrayList<>();
        if (Build.VERSION.SDK_INT >= 33) {
            p.add(Manifest.permission.READ_MEDIA_IMAGES);
            p.add(Manifest.permission.READ_MEDIA_VIDEO);
            p.add(Manifest.permission.POST_NOTIFICATIONS);
        } else {
            p.add(Manifest.permission.READ_EXTERNAL_STORAGE);
        }
        p.add(Manifest.permission.ACCESS_MEDIA_LOCATION);
        return p.toArray(new String[0]);
    }

    private void turnOn() {
        requestPermissions(wanted(), ASK);
    }

    @Override
    public void onRequestPermissionsResult(int req, String[] perms, int[] results) {
        super.onRequestPermissionsResult(req, perms, results);
        if (req != ASK) return;
        if (!BackupWorker.canRead(this)) {
            boolean some = Build.VERSION.SDK_INT >= 34
                    && checkSelfPermission(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED) == PackageManager.PERMISSION_GRANTED;
            if (!some) {
                enabled.setChecked(false);
                status.setText("Backup needs access to your photos. Tap the switch again, or allow it in Android settings.");
                permission.setVisibility(View.VISIBLE);
                return;
            }
        }
        if (Prefs.get(this).contains("since")) {
            enable(Prefs.since(this)); // turned back on: same choice as before
            return;
        }
        new AlertDialog.Builder(this)
                .setTitle("Which photos?")
                .setMessage("Back up the photos and videos already on this phone too, or only the ones you take from now on?")
                .setPositiveButton("All of them", (d, w) -> enable(0))
                .setNegativeButton("Only new ones", (d, w) -> enable(System.currentTimeMillis() / 1000))
                .setOnCancelListener(d -> enabled.setChecked(false))
                .show();
    }

    private void enable(long since) {
        Prefs.get(this).edit().putBoolean("backup", true).putLong("since", since).apply();
        Prefs.status(this, "Starting…");
        BackupScheduler.apply(this);
        BackupScheduler.now(this);
        refresh();
    }
}
