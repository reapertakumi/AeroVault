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
    private static final int PICK_TREE = 8;

    private Switch enabled;
    private TextView status;
    private Button permission;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        if (getActionBar() != null) getActionBar().setDisplayHomeAsUpEnabled(true);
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
        findViewById(R.id.albums).setOnClickListener(v -> chooseAlbums());
        findViewById(R.id.tree_add).setOnClickListener(v -> {
            try {
                startActivityForResult(new Intent(Intent.ACTION_OPEN_DOCUMENT_TREE), PICK_TREE);
            } catch (android.content.ActivityNotFoundException e) {
                status.setText("This phone has no folder picker.");
            }
        });
        findViewById(R.id.tree_remove).setOnClickListener(v -> removeTree());
        showFolders();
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
        findViewById(R.id.update).setOnClickListener(v -> Updates.check(this, true));
        findViewById(R.id.change).setOnClickListener(v -> startActivity(new Intent(this, SetupActivity.class)));
    }

    @Override
    public boolean onOptionsItemSelected(android.view.MenuItem mi) {
        if (mi.getItemId() != android.R.id.home) return super.onOptionsItemSelected(mi);
        finish();
        return true;
    }

    /** The phone's photo folders, as now chosen (the old switch: the camera only, or all). */
    private java.util.Set<String> chosen(List<Media.Album> all) {
        java.util.Set<String> s = Prefs.albums(this);
        if (s != null) return s;
        s = new java.util.TreeSet<>();
        for (Media.Album a : all) if (!Prefs.cameraOnly(this) || Media.camera(a.relPath)) s.add(a.relPath);
        return s;
    }

    private void showFolders() {
        java.util.Set<String> s = Prefs.albums(this);
        String albums;
        if (s == null) albums = Prefs.cameraOnly(this) ? "Camera only" : "All photo folders";
        else if (s.isEmpty()) albums = "None";
        else {
            List<String> names = new ArrayList<>();
            for (String p : s) names.add(Media.label(p));
            albums = String.join(", ", names);
        }
        ((TextView) findViewById(R.id.albums_now)).setText(albums);
        List<String> trees = new ArrayList<>();
        for (String t : Prefs.trees(this)) trees.add(Folders.label(t));
        ((TextView) findViewById(R.id.trees_now)).setText(trees.isEmpty() ? "None" : String.join(", ", trees));
        findViewById(R.id.tree_remove).setVisibility(trees.isEmpty() ? View.GONE : View.VISIBLE);
    }

    private void chooseAlbums() {
        if (!BackupWorker.canRead(this) && !BackupWorker.canReadSome(this)) {
            requestPermissions(wanted(), ASK);
            return;
        }
        List<Media.Album> all;
        try {
            all = Media.albums(this);
        } catch (RuntimeException e) {
            status.setText("Can't list the photo folders: " + e.getMessage());
            return;
        }
        java.util.Set<String> now = chosen(all);
        for (String p : now) { // chosen before but empty now: keep it listed
            boolean found = false;
            for (Media.Album a : all) found |= a.relPath.equals(p);
            if (!found) {
                Media.Album a = new Media.Album();
                a.relPath = p;
                a.name = Media.label(p);
                all.add(a);
            }
        }
        String[] labels = new String[all.size()];
        boolean[] on = new boolean[all.size()];
        for (int i = 0; i < all.size(); i++) {
            Media.Album a = all.get(i);
            labels[i] = a.name + "  (" + a.count + ")\n" + a.relPath;
            on[i] = now.contains(a.relPath);
        }
        new AlertDialog.Builder(this)
                .setTitle("Photo folders to back up")
                .setMultiChoiceItems(labels, on, (d, i, checked) -> on[i] = checked)
                .setPositiveButton("Save", (d, w) -> {
                    java.util.Set<String> s = new java.util.TreeSet<>();
                    for (int i = 0; i < on.length; i++) if (on[i]) s.add(all.get(i).relPath);
                    Prefs.albums(this, s);
                    showFolders();
                    if (Prefs.backupOn(this)) BackupScheduler.now(this);
                })
                .setNegativeButton("Cancel", null)
                .show();
    }

    private void removeTree() {
        List<String> trees = new ArrayList<>(Prefs.trees(this));
        if (trees.isEmpty()) return;
        String[] labels = new String[trees.size()];
        for (int i = 0; i < trees.size(); i++) labels[i] = Folders.label(trees.get(i));
        new AlertDialog.Builder(this)
                .setTitle("Stop backing up which folder?")
                .setItems(labels, (d, i) -> {
                    String t = trees.get(i);
                    java.util.Set<String> s = Prefs.trees(this);
                    s.remove(t);
                    Prefs.trees(this, s);
                    try {
                        getContentResolver().releasePersistableUriPermission(Uri.parse(t), Intent.FLAG_GRANT_READ_URI_PERMISSION);
                    } catch (SecurityException ignored) {
                    }
                    showFolders();
                })
                .setNegativeButton("Cancel", null)
                .show();
    }

    @Override
    protected void onActivityResult(int req, int result, Intent data) {
        super.onActivityResult(req, result, data);
        if (req != PICK_TREE || result != RESULT_OK || data == null || data.getData() == null) return;
        Uri tree = data.getData();
        try {
            getContentResolver().takePersistableUriPermission(tree, Intent.FLAG_GRANT_READ_URI_PERMISSION);
        } catch (SecurityException e) {
            status.setText("Android did not allow reading that folder.");
            return;
        }
        java.util.Set<String> s = Prefs.trees(this);
        s.add(tree.toString());
        Prefs.trees(this, s);
        showFolders();
        if (Prefs.backupOn(this)) BackupScheduler.now(this);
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
        long n;
        try (DoneDb db = new DoneDb(this)) {
            n = db.count();
        }
        ((TextView) findViewById(R.id.server)).setText("Connected to " + Prefs.server(this)
                + "\n" + n + (n == 1 ? " photo or video" : " photos and videos") + " backed up from this phone\nVersion " + BuildConfig.VERSION_NAME);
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
