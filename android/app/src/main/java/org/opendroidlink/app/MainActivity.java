package org.opendroidlink.app;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Insets;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.media.projection.MediaProjectionManager;
import android.media.projection.MediaProjectionConfig;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PersistableBundle;
import android.view.View;
import android.view.WindowInsets;
import android.widget.Button;
import android.widget.Spinner;
import android.widget.SeekBar;
import android.widget.ArrayAdapter;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

public class MainActivity extends Activity {
    private static final int BG=0xfff1f5f9, INK=0xff14263b, MUTED=0xff52677d, BLUE=0xff1758b5, WHITE=Color.WHITE;
    private TextView state, address, message;
    private Button start, stop, copy, token, share;
    private String lastStatus;
    private boolean lastRunning;
    private Spinner qualityMode;
    private SeekBar jpegQuality;
    private final Handler handler=new Handler(Looper.getMainLooper());
    private int dp(float v){return Math.round(v*getResources().getDisplayMetrics().density);}
    private GradientDrawable shape(int color,int radius){GradientDrawable d=new GradientDrawable();d.setColor(color);d.setCornerRadius(dp(radius));return d;}
    private TextView label(String value,int size,int color,boolean bold){TextView t=new TextView(this);t.setText(value);t.setTextSize(size);t.setTextColor(color);if(bold)t.setTypeface(Typeface.DEFAULT,Typeface.BOLD);return t;}
    private void add(LinearLayout parent,View v,int top){LinearLayout.LayoutParams lp=new LinearLayout.LayoutParams(-1,-2);lp.topMargin=dp(top);parent.addView(v,lp);}
    private LinearLayout card(){LinearLayout l=new LinearLayout(this);l.setOrientation(LinearLayout.VERTICAL);l.setPadding(dp(18),dp(18),dp(18),dp(18));l.setBackground(shape(WHITE,18));return l;}
    private Button button(String title,boolean primary){Button b=new Button(this);b.setText(title);b.setAllCaps(false);b.setTextSize(15);b.setMinHeight(dp(48));b.setTextColor(primary?WHITE:BLUE);b.setBackgroundTintList(new ColorStateList(new int[][]{new int[]{-android.R.attr.state_enabled},new int[]{}},new int[]{0xffdce3eb,primary?BLUE:0xffe5eefb}));return b;}
    private String currentUrl(){if(!CaptureService.running)return null;for(String line:CaptureService.status.split("\\n")){if(line.startsWith("http://")||line.startsWith("https://"))return line.trim();}return null;}
    private void copyPrivate(String value,String name){if(value==null||value.isEmpty())return;ClipboardManager cm=getSystemService(ClipboardManager.class);ClipData clip=ClipData.newPlainText(name,value);if(Build.VERSION.SDK_INT>=24){PersistableBundle extras=new PersistableBundle();extras.putBoolean("android.content.extra.IS_SENSITIVE",true);clip.getDescription().setExtras(extras);}cm.setPrimaryClip(clip);Toast.makeText(this,name+" copied. Keep it private.",Toast.LENGTH_SHORT).show();}
    private final Runnable refresh=new Runnable(){public void run(){String value=CaptureService.status;String url=currentUrl();boolean ready=url!=null;boolean running=CaptureService.running;
        if(!value.equals(lastStatus)||running!=lastRunning){lastStatus=value;lastRunning=running;address.setText(ready?url:"Connection URL will appear here.");message.setText(ready?"Use this private link in the Windows app. Stop sharing to revoke it.":value);
        state.setText(ready?"●  Sharing active":running?"●  Starting":"○  Not sharing");state.setTextColor(ready?0xff137749:MUTED);
        copy.setEnabled(ready);token.setEnabled(ready);share.setEnabled(ready);start.setEnabled(!running);stop.setEnabled(running);qualityMode.setEnabled(!running);jpegQuality.setEnabled(!running); } handler.postDelayed(this,800);}};
    @Override public void onCreate(Bundle saved){super.onCreate(saved);
        getWindow().setStatusBarColor(BG);getWindow().setNavigationBarColor(BG);
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR|(Build.VERSION.SDK_INT>=26?View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR:0));
        ScrollView scroll=new ScrollView(this);scroll.setBackgroundColor(BG);scroll.setFillViewport(true);scroll.setClipToPadding(false);
        LinearLayout root=new LinearLayout(this);root.setOrientation(LinearLayout.VERTICAL);root.setPadding(dp(20),dp(24),dp(20),dp(24));scroll.addView(root,new ScrollView.LayoutParams(-1,-2));
        if(Build.VERSION.SDK_INT>=35){getWindow().setDecorFitsSystemWindows(false);scroll.setOnApplyWindowInsetsListener((v,insets)->{Insets i=insets.getInsets(WindowInsets.Type.systemBars()|WindowInsets.Type.displayCutout());v.setPadding(i.left,i.top,i.right,i.bottom);return insets;});}
        ImageView brandIcon=new ImageView(this);brandIcon.setImageResource(R.mipmap.ic_launcher);brandIcon.setContentDescription(getString(R.string.app_name));
        LinearLayout.LayoutParams brandLp=new LinearLayout.LayoutParams(dp(64),dp(64));root.addView(brandIcon,brandLp);
        add(root,label("OPEN SOURCE  /  PREVIEW 0.4.6",12,BLUE,true),12);
        add(root,label("OpenDroidLink",30,INK,true),8);
        add(root,label("Your Android screen, on your computer.",15,MUTED,false),5);
        LinearLayout session=card();add(root,session,24);add(session,label("01   Screen sharing",18,INK,true),0);
        state=label("○  Not sharing",15,MUTED,true);add(session,state,12);
        add(session,label("Full screen sharing • Quality (before Start)",13,MUTED,true),12);
        qualityMode=new Spinner(this);ArrayAdapter<String> modes=new ArrayAdapter<>(this,android.R.layout.simple_spinner_item,new String[]{"Balanced — 1440 px / 20 FPS max","Detail — 1920 px / 15 FPS max","Light — 960 px / 15 FPS max","Native (up to 4096 px) / 12 FPS max"});modes.setDropDownViewResource(android.R.layout.simple_spinner_dropdown_item);qualityMode.setAdapter(modes);add(session,qualityMode,6);
        android.content.SharedPreferences prefs=getSharedPreferences("quality",MODE_PRIVATE);
        qualityMode.setSelection(Math.max(0,Math.min(3,prefs.getInt("mode",0))));
        TextView qualityLabel=label("JPEG quality",13,MUTED,true);add(session,qualityLabel,10);
        jpegQuality=new SeekBar(this);jpegQuality.setMax(50);jpegQuality.setProgress(Math.max(0,Math.min(50,prefs.getInt("jpeg",92)-50)));add(session,jpegQuality,2);
        qualityLabel.setText("JPEG quality: "+(50+jpegQuality.getProgress())+"%");
        jpegQuality.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener(){public void onProgressChanged(SeekBar bar,int n,boolean fromUser){qualityLabel.setText("JPEG quality: "+(50+n)+"%");}public void onStartTrackingTouch(SeekBar bar){}public void onStopTrackingTouch(SeekBar bar){}});
        start=button("Start screen sharing",true);add(session,start,16);start.setOnClickListener(v->{if(CaptureService.running)return;MediaProjectionManager m=getSystemService(MediaProjectionManager.class);Intent consent = Build.VERSION.SDK_INT >= 34
                ? m.createScreenCaptureIntent(MediaProjectionConfig.createConfigForDefaultDisplay())
                : m.createScreenCaptureIntent();
            startActivityForResult(consent,100);});
        stop=button("Stop sharing",false);stop.setEnabled(false);add(session,stop,6);stop.setOnClickListener(v->stopService(new Intent(this,CaptureService.class)));
        LinearLayout conn=card();add(root,conn,16);add(conn,label("02   Connect to Windows",18,INK,true),0);
        add(conn,label("Private connection URL",13,MUTED,true),12);address=label("Connection URL will appear here.",14,INK,false);address.setTypeface(Typeface.MONOSPACE);address.setTextIsSelectable(true);address.setPadding(dp(12),dp(12),dp(12),dp(12));address.setBackground(shape(0xffedf2f8,10));add(conn,address,8);
        copy=button("Copy connection URL",true);copy.setEnabled(false);add(conn,copy,12);copy.setOnClickListener(v->copyPrivate(currentUrl(),"Connection URL"));
        token=button("Copy token only",false);token.setEnabled(false);add(conn,token,6);token.setOnClickListener(v->{String url=currentUrl();if(url!=null)copyPrivate(Uri.parse(url).getQueryParameter("token"),"Session token");});
        share=button("Share connection URL",false);share.setEnabled(false);add(conn,share,6);share.setOnClickListener(v->{String url=currentUrl();if(url==null)return;new AlertDialog.Builder(this).setTitle("Share private session URL?").setMessage("Anyone on the network with this link can view your current screen. Send only to your own trusted device.").setNegativeButton("Cancel",null).setPositiveButton("Share",(d,w)->{if(!url.equals(currentUrl()))return;Intent send=new Intent(Intent.ACTION_SEND);send.setType("text/plain");send.putExtra(Intent.EXTRA_TEXT,url);startActivity(Intent.createChooser(send,"Send to your own device"));}).show();});
        message=label("Connect to trusted Wi-Fi and start sharing.",13,MUTED,false);add(conn,message,14);
        LinearLayout privacy=card();add(root,privacy,16);add(privacy,label("Privacy & USB control",16,INK,true),0);add(privacy,label("Video is not encrypted. Use trusted local Wi-Fi only. Stop sharing before opening sensitive information. Connect USB to Windows for keyboard and optional mouse; no accessibility or developer mode required on compatible phones.",14,MUTED,false),8);
        setContentView(scroll);if(Build.VERSION.SDK_INT>=35)scroll.requestApplyInsets();
        if(Build.VERSION.SDK_INT>=33&&checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS)!=android.content.pm.PackageManager.PERMISSION_GRANTED)requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS},101);
    }
    @Override protected void onResume(){super.onResume();handler.removeCallbacks(refresh);handler.post(refresh);}
    @Override protected void onPause(){handler.removeCallbacks(refresh);super.onPause();}
    @Override protected void onActivityResult(int request,int result,Intent data){super.onActivityResult(request,result,data);if(request==100&&result==RESULT_OK&&data!=null){getSharedPreferences("quality",MODE_PRIVATE).edit().putInt("mode",qualityMode.getSelectedItemPosition()).putInt("jpeg",50+jpegQuality.getProgress()).apply();Intent s=new Intent(this,CaptureService.class).putExtra("result",result).putExtra("data",data).putExtra("qualityMode",qualityMode.getSelectedItemPosition()).putExtra("jpegQuality",50+jpegQuality.getProgress());if(Build.VERSION.SDK_INT>=26)startForegroundService(s);else startService(s);}}
}
