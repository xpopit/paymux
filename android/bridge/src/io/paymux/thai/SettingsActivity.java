package io.paymux.thai;

import android.Manifest;
import android.app.Activity;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.os.Bundle;
import android.provider.Settings;
import android.text.InputType;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import java.net.URI;

public final class SettingsActivity extends Activity {
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        SharedPreferences config = Delivery.settings(this);
        LinearLayout panel = new LinearLayout(this);
        panel.setOrientation(LinearLayout.VERTICAL);
        int margin = (int) (getResources().getDisplayMetrics().density * 24);
        panel.setPadding(margin, margin, margin, margin);
        ScrollView scroll = new ScrollView(this);
        scroll.addView(panel);
        setContentView(scroll);

        TextView title = new TextView(this);
        title.setText("Paymux Thai Bridge");
        title.setTextSize(24);
        panel.addView(title);

        EditText endpoint = field(panel, config, "endpoint", "Paymux device endpoint", InputType.TYPE_TEXT_VARIATION_URI);
        EditText token = field(panel, config, "token", "Device token", InputType.TYPE_TEXT_VARIATION_PASSWORD);
        EditText sms = field(panel, config, "sms", "Exact bank SMS sender", InputType.TYPE_CLASS_TEXT);
        EditText notifications = field(panel, config, "notification", "Exact bank app package", InputType.TYPE_CLASS_TEXT);

        Button save = button(panel, "Save");
        save.setOnClickListener(view -> {
            String address = endpoint.getText().toString().trim();
            String secret = token.getText().toString().trim();
            if (!validEndpoint(address) || secret.length() < 32) {
                Toast.makeText(this, "Enter the Paymux endpoint and a device token of at least 32 characters.", Toast.LENGTH_LONG).show();
                return;
            }
            Delivery.configure(this, address, secret, sms.getText().toString().trim(),
                    notifications.getText().toString().trim());
            Toast.makeText(this, "Bridge settings saved.", Toast.LENGTH_SHORT).show();
        });

        button(panel, "Allow bank SMS").setOnClickListener(view -> {
            if (checkSelfPermission(Manifest.permission.RECEIVE_SMS) != PackageManager.PERMISSION_GRANTED) {
                requestPermissions(new String[]{Manifest.permission.RECEIVE_SMS}, 1);
            } else {
                Toast.makeText(this, "SMS permission is enabled.", Toast.LENGTH_SHORT).show();
            }
        });
        button(panel, "Open notification access").setOnClickListener(view ->
                startActivity(new Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS)));
        Delivery.schedule(this);
    }

    private static boolean validEndpoint(String text) {
        try {
            URI url = URI.create(text);
            String host = url.getHost();
            boolean local = "10.0.2.2".equals(host) || "127.0.0.1".equals(host);
            return host != null && ("https".equalsIgnoreCase(url.getScheme())
                    || local && "http".equals(url.getScheme()))
                    && url.getUserInfo() == null && url.getQuery() == null && url.getFragment() == null
                    && url.getPath().matches("/integrations/promptpay/device/pa_[a-z0-9]+");
        } catch (IllegalArgumentException error) {
            return false;
        }
    }

    private EditText field(LinearLayout panel, SharedPreferences config, String key, String label, int type) {
        TextView name = new TextView(this);
        name.setText(label);
        panel.addView(name);
        EditText input = new EditText(this);
        input.setSingleLine(true);
        input.setInputType(InputType.TYPE_CLASS_TEXT | type);
        input.setText(config.getString(key, ""));
        panel.addView(input);
        return input;
    }

    private Button button(LinearLayout panel, String label) {
        Button button = new Button(this);
        button.setText(label);
        panel.addView(button);
        return button;
    }
}
