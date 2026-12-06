package org.opendroidlink.app;
import android.app.*;
import android.content.*;
import android.graphics.*;
import android.hardware.display.*;
import android.media.*;
import android.media.projection.*;
import android.net.*;
import android.os.*;
import android.util.DisplayMetrics;
import android.view.WindowManager;
import java.io.*;
import java.net.*;
import java.nio.*;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.*;
import java.util.concurrent.*;

public class CaptureService extends Service {
    public static volatile String status="Not sharing. Connect to trusted Wi-Fi and press Start.";
    public static volatile boolean running=false;
    private volatile byte[] frame;
    private volatile ServerSocket server;
    private final Set<Socket> clients=Collections.newSetFromMap(new ConcurrentHashMap<Socket,Boolean>());
    private final ExecutorService workers=Executors.newFixedThreadPool(2);
    private HandlerThread captureThread;
    private Handler handler;
    private MediaProjection projection;
    private VirtualDisplay display;
    private ImageReader reader;
    private Bitmap bitmap, cropped, latest;
    private boolean dirty;
    private Canvas cropCanvas;
    private ByteBuffer padding;
    private final ByteArrayOutputStream jpegBuffer=new ByteArrayOutputStream(128*1024);
    private final Paint cropPaint=new Paint();
    private final Object frameSignal=new Object();
    private final java.util.concurrent.atomic.AtomicInteger viewers=new java.util.concurrent.atomic.AtomicInteger();
    private int maxEdge=720, fps=20, quality=85;
    private volatile boolean active;
    private final Runnable captureTick=new Runnable(){public void run(){
        if(!active)return;
        long begin=SystemClock.uptimeMillis();
        try { captureLatest(); } catch(RuntimeException e){android.util.Log.w("OpenDroidLink","Capture frame failed",e);}
        if(active)handler.postDelayed(this,Math.max(5,(viewers.get()==0?150:1000/fps)-(SystemClock.uptimeMillis()-begin)));
    }};
    private int width,height,density;
    private String token;
    private InetAddress ip;
    private volatile boolean closing;
    @Override public IBinder onBind(Intent i){return null;}
    @Override public int onStartCommand(Intent i,int flags,int id){
        if(i!=null&&"stop".equals(i.getAction())){stopSelf();return START_NOT_STICKY;}
        if(running)return START_NOT_STICKY;
        if(i==null){stopSelf();return START_NOT_STICKY;}
        if("stop".equals(i.getAction())){stopSelf();return START_NOT_STICKY;}
        NotificationManager nm=getSystemService(NotificationManager.class);
        if(Build.VERSION.SDK_INT>=26)nm.createNotificationChannel(new NotificationChannel("screen","Screen sharing",NotificationManager.IMPORTANCE_LOW));
        Intent st=new Intent(this,CaptureService.class).setAction("stop");
        PendingIntent pi=PendingIntent.getService(this,0,st,PendingIntent.FLAG_UPDATE_CURRENT|PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder nb=Build.VERSION.SDK_INT>=26?new Notification.Builder(this,"screen"):new Notification.Builder(this);
        nb.setContentTitle("OpenDroidLink is sharing your screen").setContentText("Tap Stop to end sharing").setSmallIcon(android.R.drawable.ic_menu_camera).setOngoing(true).addAction(android.R.drawable.ic_menu_close_clear_cancel,"Stop",pi);
        startForeground(1,nb.build());
        try {
            ip=wifiAddress();if(ip==null)throw new IOException("Connect to Wi-Fi first");
            byte[] random=new byte[24];new SecureRandom().nextBytes(random);token=android.util.Base64.encodeToString(random,android.util.Base64.URL_SAFE|android.util.Base64.NO_WRAP|android.util.Base64.NO_PADDING);
            server=new ServerSocket();server.setReuseAddress(true);server.bind(new InetSocketAddress(ip,8080));
            Intent data=i.getParcelableExtra("data");
            projection=getSystemService(MediaProjectionManager.class).getMediaProjection(i.getIntExtra("result",Activity.RESULT_CANCELED),data);
            if(projection==null)throw new IOException("Screen sharing permission denied");
            int mode=i.getIntExtra("qualityMode",0);
            if(mode==1){maxEdge=960;fps=15;quality=90;}
            else if(mode==2){maxEdge=540;fps=12;quality=78;}
            captureThread=new HandlerThread("ScreenCapture",android.os.Process.THREAD_PRIORITY_BACKGROUND);captureThread.start();handler=new Handler(captureThread.getLooper());
            DisplayMetrics m=new DisplayMetrics();getSystemService(WindowManager.class).getDefaultDisplay().getRealMetrics(m);density=m.densityDpi;
            float scale=Math.min(1f,(float)maxEdge/Math.max(m.widthPixels,m.heightPixels));width=Math.max(1,Math.round(m.widthPixels*scale));height=Math.max(1,Math.round(m.heightPixels*scale));
            projection.registerCallback(new MediaProjection.Callback(){@Override public void onStop(){if(!closing)stopSelf();}@Override public void onCapturedContentVisibilityChanged(boolean visible){
                // A hidden capture is not a live full-screen view. End the session
                // rather than silently serving a stale image to the computer.
                if(!visible && active && !closing){
                    status="Sharing stopped: captured content is no longer visible. Start again and select the entire screen.";
                    active=false;
                    stopSelf();
                }
            }
            @Override public void onCapturedContentResize(int w,int h){if(!active||w<1||h<1)return;float s=Math.min(1f,(float)maxEdge/Math.max(w,h));int nw=Math.max(1,Math.round(w*s)),nh=Math.max(1,Math.round(h*s));if(nw==width&&nh==height)return;try{replaceReader(nw,nh);}catch(Exception e){stopSelf();}}},handler);
            reader=createReader(width,height);display=projection.createVirtualDisplay("OpenDroidLink",width,height,density,DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,reader.getSurface(),null,handler);
            active=true;running=true;status="Sharing on trusted Wi-Fi. Enter this URL in Windows:\nhttp://"+ip.getHostAddress()+":8080/stream.mjpeg?token="+token+"\n\nStop sharing to revoke this session.";
            handler.post(captureTick);
            new Thread(this::accept,"ScreenServer").start();
        } catch(Exception e){status="Could not start: "+e.getMessage();stopSelf();}
        return START_NOT_STICKY;
    }
    private InetAddress wifiAddress(){ConnectivityManager cm=getSystemService(ConnectivityManager.class);for(Network n:cm.getAllNetworks()){NetworkCapabilities c=cm.getNetworkCapabilities(n);if(c==null||!c.hasTransport(NetworkCapabilities.TRANSPORT_WIFI))continue;LinkProperties p=cm.getLinkProperties(n);if(p==null)continue;for(LinkAddress a:p.getLinkAddresses())if(a.getAddress() instanceof Inet4Address&&!a.getAddress().isLoopbackAddress())return a.getAddress();}return null;}
    private ImageReader createReader(int w,int h){return ImageReader.newInstance(w,h,PixelFormat.RGBA_8888,2);}
    private void releaseBitmaps(){if(bitmap!=null)bitmap.recycle();if(cropped!=null)cropped.recycle();bitmap=null;cropped=null;latest=null;dirty=false;cropCanvas=null;padding=null;}
    private void replaceReader(int w,int h){ImageReader old=reader;ImageReader next=createReader(w,h);try{display.resize(w,h,density);display.setSurface(next.getSurface());reader=next;width=w;height=h;if(old!=null)old.close();releaseBitmaps();frame=null;}catch(RuntimeException e){next.close();throw e;}}
    // Poll only at the selected rate; always drain old images, even when nobody is watching.
    private void captureLatest(){
        if(reader==null)return;
        if(viewers.get()==0)frame=null;
        Bitmap target=latest;
        try(Image img=reader.acquireLatestImage()){
            if(img!=null){
            Image.Plane plane=img.getPlanes()[0];
            if(plane.getPixelStride()!=4)return;
            int stride=plane.getRowStride()/4,w=img.getWidth(),h=img.getHeight();
            if(stride<w)return;
            if(bitmap==null||bitmap.getWidth()!=stride||bitmap.getHeight()!=h){releaseBitmaps();bitmap=Bitmap.createBitmap(stride,h,Bitmap.Config.ARGB_8888);}
            ByteBuffer b=plane.getBuffer();b.rewind();int need=bitmap.getByteCount();
            if(b.remaining()<need){
                if(padding==null||padding.capacity()!=need)padding=ByteBuffer.allocateDirect(need);
                padding.clear();padding.put(b);while(padding.position()<need)padding.put((byte)0);padding.flip();b=padding;
            }
            bitmap.copyPixelsFromBuffer(b);
            target=bitmap;
            if(stride!=w){
                if(cropped==null||cropped.getWidth()!=w||cropped.getHeight()!=h){if(cropped!=null)cropped.recycle();cropped=Bitmap.createBitmap(w,h,Bitmap.Config.ARGB_8888);cropCanvas=new Canvas(cropped);}
                cropCanvas.drawBitmap(bitmap,0f,0f,cropPaint);target=cropped;
            }
            latest=target;dirty=true;
            }
        } // Release the ImageReader buffer before JPEG compression.
        if(!active||viewers.get()==0||target==null||(!dirty&&frame!=null))return;
        jpegBuffer.reset();
        if(target.compress(Bitmap.CompressFormat.JPEG,quality,jpegBuffer)&&active){
            byte[] next=jpegBuffer.toByteArray();dirty=false;
            synchronized(frameSignal){frame=next;frameSignal.notifyAll();}
        }
    }
    private void accept(){while(active){try{Socket s=server.accept();if(clients.size()>=2){s.close();continue;}clients.add(s);workers.execute(()->serve(s));}catch(Exception e){if(active)stopSelf();break;}}}
    private String line(InputStream in)throws IOException{ByteArrayOutputStream b=new ByteArrayOutputStream();for(int i=0;i<8192;i++){int c=in.read();if(c<0)throw new EOFException();if(c=='\n')return b.toString("US-ASCII").trim();b.write(c);}throw new IOException("Header too long");}
    private void serve(Socket s){boolean authorized=false;try(Socket socket=s){
        socket.setSoTimeout(5000);socket.setTcpNoDelay(true);
        InputStream in=new BufferedInputStream(socket.getInputStream());OutputStream out=new BufferedOutputStream(socket.getOutputStream(),32*1024);
        String req=line(in);boolean end=false;for(int i=0;i<40;i++){if(line(in).isEmpty()){end=true;break;}}if(!end)return;
        String expected="GET /stream.mjpeg?token="+token+" HTTP/";
        if(!req.startsWith(expected)){out.write("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".getBytes(StandardCharsets.US_ASCII));out.flush();return;}
        out.write("HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=frame\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n".getBytes(StandardCharsets.US_ASCII));out.flush();
        authorized=true;viewers.incrementAndGet();byte[] last=null;
        while(active&&!socket.isClosed()){
            byte[] f;
            synchronized(frameSignal){
                long until=SystemClock.elapsedRealtime()+2000;
                while(active&&(frame==null||frame==last)){
                    long left=until-SystemClock.elapsedRealtime();if(left<=0)break;
                    frameSignal.wait(left);
                }
                f=frame;
            }
            if(!active)break;if(f==null)continue; // repeat the last image occasionally to detect dead sockets
            out.write(("--frame\r\nContent-Type: image/jpeg\r\nContent-Length: "+f.length+"\r\n\r\n").getBytes(StandardCharsets.US_ASCII));out.write(f);out.write(new byte[]{13,10});out.flush();last=f;
        }
    }catch(Exception ignored){}finally{if(authorized)viewers.decrementAndGet();clients.remove(s);}}
    private void releaseCapture(){if(display!=null){display.release();display=null;}if(reader!=null){reader.close();reader=null;}releaseBitmaps();if(projection!=null){projection.stop();projection=null;}if(captureThread!=null)captureThread.quitSafely();}
    @Override public void onDestroy(){closing=true;active=false;running=false;frame=null;synchronized(frameSignal){frameSignal.notifyAll();}try{if(server!=null)server.close();}catch(Exception ignored){}for(Socket s:clients)try{s.close();}catch(Exception ignored){}workers.shutdownNow();
        if(handler!=null){handler.removeCallbacks(captureTick);handler.postAtFrontOfQueue(this::releaseCapture);}else releaseCapture();
        if(!status.startsWith("Could not start")&&!status.startsWith("Sharing stopped:"))status="Not sharing. Previous link is revoked.";stopForeground(true);super.onDestroy();}
}
