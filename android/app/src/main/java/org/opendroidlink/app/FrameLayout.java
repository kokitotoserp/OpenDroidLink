package org.opendroidlink.app;

import java.nio.ByteBuffer;

/** Pure Java sizing and row packing; shared by capture code and host tests. */
final class FrameLayout {
    static int[] fit(int w,int h,int maxEdge) {
        if(w<1 || h<1 || maxEdge<1) throw new IllegalArgumentException("Invalid dimensions");
        double s=Math.min(1d,(double)maxEdge/Math.max(w,h));
        return new int[]{Math.max(1,(int)Math.round(w*s)),Math.max(1,(int)Math.round(h*s))};
    }
    static int bytes(int w,int h) {
        if(w<1||h<1||w>4096||h>4096)throw new IllegalArgumentException("Invalid frame size");
        return Math.multiplyExact(Math.multiplyExact(w,h),4);
    }
    // Android planes may have row padding or omit the padding on the last row.
    // Never copy that padding into a displayed pixel, or zero-fill missing pixels.
    static ByteBuffer packed(ByteBuffer source,int w,int h,int rowStride,ByteBuffer reuse) {
        int total=bytes(w,h), row=Math.multiplyExact(w,4);
        ByteBuffer b=source.duplicate();int base=b.position();
        long required=(long)(h-1)*rowStride+row;
        if(rowStride<row || required>b.remaining())throw new IllegalArgumentException("Truncated RGBA plane");
        if(rowStride==row){b.limit(base+total);return b.slice();}
        if(reuse==null||reuse.capacity()<total)throw new IllegalArgumentException("Missing row buffer");
        reuse.clear();
        for(int y=0;y<h;y++){
            int begin=base+y*rowStride;b.limit(source.limit());b.position(begin);b.limit(begin+row);reuse.put(b);
        }
        reuse.flip();return reuse;
    }
}
