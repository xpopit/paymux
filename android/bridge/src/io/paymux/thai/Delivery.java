package io.paymux.thai;

import android.app.job.JobInfo;
import android.app.job.JobParameters;
import android.app.job.JobScheduler;
import android.app.job.JobService;
import android.content.ComponentName;
import android.content.Context;
import android.content.SharedPreferences;

import org.json.JSONException;
import org.json.JSONObject;

import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.HashSet;
import java.util.Collections;
import java.util.Set;
import java.util.regex.Pattern;

public final class Delivery extends JobService {
    private static final int JOB_ID = 35519;
    private static final String QUEUE = "queue";
    private static final Pattern INCOMING = Pattern.compile("(?i)\\breceived\\b|\\bcredited\\b|เงินเข้า|รับโอน|ได้รับเงิน");
    private static final Pattern ONE_TIME_CODE = Pattern.compile("(?i)\\bOTP\\b|verification code|รหัสยืนยัน");
    private static final Pattern CURRENCY = Pattern.compile("(?i)THB|฿|บาท");

    static SharedPreferences settings(Context context) {
        return context.getSharedPreferences("bridge", MODE_PRIVATE);
    }

    static synchronized void configure(Context context, String endpoint, String token, String sms, String notification) {
        SharedPreferences shared = settings(context);
        SharedPreferences.Editor edit = shared.edit().putString("endpoint", endpoint).putString("token", token)
                .putString("sms", sms).putString("notification", notification);
        if (!endpoint.equals(shared.getString("endpoint", "")) || !token.equals(shared.getString("token", ""))
                || !sms.equals(shared.getString("sms", "")) || !notification.equals(shared.getString("notification", ""))) {
            edit.remove(QUEUE);
        }
        edit.commit();
        schedule(context);
    }

    static synchronized void enqueue(Context context, String source, String sender, String text, long observedAt) {
        SharedPreferences shared = settings(context);
        String allowed = shared.getString(source, "");
        if (allowed.isEmpty() || !allowed.equalsIgnoreCase(sender) || text.length() > 4096
                || !INCOMING.matcher(text).find() || !CURRENCY.matcher(text).find()
                || ONE_TIME_CODE.matcher(text).find()) return;
        try {
            String event = new JSONObject().put("source", source).put("sender", sender)
                    .put("text", text).put("observed_at", observedAt).toString();
            Set<String> queue = new HashSet<>(shared.getStringSet(QUEUE, Collections.emptySet()));
            if (queue.size() < 100 && queue.add(event)) shared.edit().putStringSet(QUEUE, queue).commit();
            schedule(context);
        } catch (JSONException error) {
            throw new IllegalArgumentException("Invalid bank event", error);
        }
    }

    static synchronized void schedule(Context context) {
        if (settings(context).getStringSet(QUEUE, Collections.emptySet()).isEmpty()) return;
        JobScheduler scheduler = context.getSystemService(JobScheduler.class);
        if (scheduler.getPendingJob(JOB_ID) != null) return;
        scheduler.schedule(new JobInfo.Builder(JOB_ID, new ComponentName(context, Delivery.class))
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY).setPersisted(true)
                .setBackoffCriteria(10_000L, JobInfo.BACKOFF_POLICY_EXPONENTIAL).build());
    }

    @Override public boolean onStartJob(JobParameters job) {
        new Thread(() -> jobFinished(job, drain()), "paymux-delivery").start();
        return true;
    }

    @Override public boolean onStopJob(JobParameters job) {
        return true;
    }

    private boolean drain() {
        SharedPreferences shared = settings(this);
        for (;;) {
            String event;
            String endpoint;
            String token;
            synchronized (Delivery.class) {
                Set<String> queue = shared.getStringSet(QUEUE, Collections.emptySet());
                if (queue.isEmpty()) return false;
                event = queue.iterator().next();
                endpoint = shared.getString("endpoint", "");
                token = shared.getString("token", "");
            }
            if (!send(endpoint, token, event)) return true;
            synchronized (Delivery.class) {
                if (!endpoint.equals(shared.getString("endpoint", "")) || !token.equals(shared.getString("token", ""))) continue;
                Set<String> queue = new HashSet<>(shared.getStringSet(QUEUE, Collections.emptySet()));
                queue.remove(event);
                if (!shared.edit().putStringSet(QUEUE, queue).commit()) return true;
            }
        }
    }

    private boolean send(String endpoint, String token, String event) {
        HttpURLConnection connection = null;
        try {
            connection = (HttpURLConnection) new URL(endpoint).openConnection();
            connection.setRequestMethod("POST");
            connection.setInstanceFollowRedirects(false);
            connection.setConnectTimeout(8_000);
            connection.setReadTimeout(8_000);
            connection.setDoOutput(true);
            connection.setRequestProperty("Content-Type", "application/json");
            connection.setRequestProperty("Authorization", "Bearer " + token);
            byte[] body = event.getBytes(StandardCharsets.UTF_8);
            connection.setFixedLengthStreamingMode(body.length);
            try (var output = connection.getOutputStream()) {
                output.write(body);
            }
            int status = connection.getResponseCode();
            return (status >= 200 && status < 300) || status == 400 || status == 422;
        } catch (java.io.IOException | IllegalArgumentException error) {
            return false;
        } finally {
            if (connection != null) connection.disconnect();
        }
    }
}
