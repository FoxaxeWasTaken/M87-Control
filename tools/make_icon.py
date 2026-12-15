import cairocffi as cairo, io
from PIL import Image
def rr(c,x,y,w,h,r):
    import math
    c.new_sub_path()
    c.arc(x+w-r,y+r,r,-math.pi/2,0); c.arc(x+w-r,y+h-r,r,0,math.pi/2)
    c.arc(x+r,y+h-r,r,math.pi/2,math.pi); c.arc(x+r,y+r,r,math.pi,1.5*math.pi); c.close_path()
def draw(size, off=False):
    import math
    s=cairo.ImageSurface(cairo.FORMAT_ARGB32,size,size); c=cairo.Context(s)
    k=size/64.0; c.scale(k,k)
    small = size<=20
    # gold border
    g=cairo.LinearGradient(0,0,64,64)
    if off: g.add_color_stop_rgb(0,.75,.75,.75); g.add_color_stop_rgb(1,.45,.45,.45)
    else:   g.add_color_stop_rgb(0,.945,.824,.478); g.add_color_stop_rgb(1,.66,.52,.12)
    rr(c,1,1,62,62,14); c.set_source(g); c.fill()
    g2=cairo.LinearGradient(0,0,0,64); g2.add_color_stop_rgb(0,.17,.17,.19); g2.add_color_stop_rgb(1,.04,.04,.05)
    rim = 4 if small else 3.5
    rr(c,1+rim,1+rim,62-2*rim,62-2*rim,11); c.set_source(g2); c.fill()
    c.set_line_cap(cairo.LINE_CAP_ROUND)
    gold=(.6,.6,.6) if off else (.83,.69,.22); red=(.5,.5,.5) if off else (.82,.08,.18)
    if small:
        ys=[20,32,44]; lw=6; knobs=[(40,gold),(24,red),(34,gold)]; kr=7
    else:
        ys=[21,32,43]; lw=4.5; knobs=[(39,gold),(25,red),(32,gold)]; kr=5.5
    for y,(kx,col) in zip(ys,knobs):
        if not small:
            c.set_source_rgb(.24,.24,.27); c.set_line_width(lw); c.move_to(15,y); c.line_to(49,y); c.stroke()
        c.set_source_rgb(1,1,1); c.set_line_width(lw); c.move_to(15,y); c.line_to(kx,y); c.stroke()
        c.arc(kx,y,kr,0,2*math.pi); c.set_source_rgb(*col); c.fill()
    b=io.BytesIO(); s.write_to_png(b); b.seek(0); return Image.open(b).convert("RGBA")
sizes=[16,20,24,32,40,48,64,128,256]
for name,off in [("app",False),("off",True)]:
    imgs=[draw(z,off) for z in sizes]
    imgs[-1].save(f"res/{name}.ico", sizes=[(z,z) for z in sizes], append_images=imgs[:-1])
p=Image.new("RGBA",(560,140),(32,32,32,255)); x=10
for off,y in ((False,8),(True,74)):
    x=10
    for z in [16,20,24,32,48,64]:
        im=draw(z,off); p.paste(im,(x,y),im); x+=z+16
big=draw(128); p.paste(big,(420,6),big)
p.save("/tmp/icon2.png")
